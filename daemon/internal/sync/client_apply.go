// client_apply.go 把"拿到字节"之后的动作集中在一处：下载、应用、回报。
//
// 与 client.go 的分界：那边只管消息的形状与分发（哪个信封走哪条通道），
// 这边管一次同步的实质（写盘、推进续拉点、回报游标）。分开的直接好处是
// 应用路径可以被单独测试——三条通道最终都汇到 applyPayload，
// 只要它对了，通道差异就只剩"字节怎么来的"。
package sync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/dirlock"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/transport"
)

// applyDownload 走 HTTP 通道取包。
func (c *Client) applyDownload(ctx context.Context, workspaceID, batchID string,
	cursor WireCursor, hasMore bool, ticket transport.DownloadTicket, packageHash string, operationID uint64) error {
	if c.Downloader == nil {
		return fmt.Errorf("http-download 通道需要 Downloader，本机未配置")
	}
	if packageHash != "" && ticket.PackageHash != "" && packageHash != ticket.PackageHash {
		return wrapLifecycleError(ErrorChecksum, fmt.Errorf("票据哈希 %s 与信封哈希 %s 不一致", ticket.PackageHash, packageHash))
	}
	if err := c.checkOperationActive(workspaceID, operationID); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(c.StateDir, "downloads"), 0o755); err != nil {
		return fmt.Errorf("create download dir: %w", err)
	}
	dest := filepath.Join(c.StateDir, "downloads", batchID+".json")
	if _, err := c.Downloader.Fetch(ctx, ticket, dest); err != nil {
		if errors.Is(err, transport.ErrPackageHashMismatch) {
			return wrapLifecycleError(ErrorChecksum, err)
		}
		return wrapLifecycleError(ErrorTransport, err)
	}
	if err := c.checkOperationActive(workspaceID, operationID); err != nil {
		return err
	}
	raw, err := os.ReadFile(dest)
	if err != nil {
		return fmt.Errorf("read downloaded package: %w", err)
	}
	reportHash := ticket.PackageHash
	if reportHash == "" {
		reportHash = payloadSHA256(raw)
	}
	if err := c.sendBatchComplete(workspaceID, batchID, reportHash, operationID); err != nil {
		return err
	}
	if err := c.applyPayload(ctx, workspaceID, cursor, raw, hasMore, operationID); err != nil {
		return err
	}
	// 应用成功后才删：失败时留着，下次续传不必重下。
	_ = os.Remove(dest)
	return nil
}

// applyPayload 是"字节 → 磁盘 → 回报"的唯一入口。
//
// 三条通道都汇到这里：单帧、分片重组、HTTP 下载拿到的都是同一份序列化字节，
// 所以只应有一次解析与一次应用。
func (c *Client) applyPayload(ctx context.Context, workspaceID string, cursor WireCursor,
	raw []byte, hasMore bool, operationID uint64) error {
	binding, ok := c.bindingOf(workspaceID)
	if !ok {
		return fmt.Errorf("workspace %s 未绑定本地目录", workspaceID)
	}
	if _, lockErr := c.acquireOperationTarget(workspaceID, binding.LocalPath, operationID); lockErr != nil {
		return lockErr
	}
	// 规范目录占用由当前 operation 持续持有，直到 completePage 完成整次同步或失败/断连释放，
	// 避免 has_more 多页等待间隙被指向同一目录的另一 workspace 抢占。

	pageStart := time.Now()
	pulling := c.takePullDuration(workspaceID)

	ws, err := c.Engine.OpenWorkspace(binding.ProjectID, binding.LocalPath, c.StateDir, binding.Policy)
	if err != nil {
		return err
	}
	pkg, err := ParsePackage(raw)
	if err != nil {
		return err
	}
	if pkg.WorkspaceID != "" && pkg.WorkspaceID != workspaceID {
		return fmt.Errorf("包内 workspace %q 与信封 %q 不一致", pkg.WorkspaceID, workspaceID)
	}

	c.emitOperationSnapshot(workspaceID, operationID, PhaseApplying, func(event *LifecycleEvent) {
		event.HasMore = hasMore
		event.Files = pkg.FileCount()
		event.Cursor = cursor.AfterChangeSetID
	})
	if err := c.checkOperationActive(workspaceID, operationID); err != nil {
		return err
	}
	reporter := c.newProgressReporter(workspaceID, c.Engine.Limits.ProgressMinInterval)
	reporter.phase("verifying", 0, pkg.FileCount(), "", 0)
	tail := TailCursor{UpdateTime: cursor.TailUpdateTime, ChangeID: cursor.TailChangeID}
	outcome, err := c.Engine.ApplyPackage(ws, pkg, tail, reporter.event)
	if activeErr := c.checkOperationActive(workspaceID, operationID); activeErr != nil {
		if err != nil {
			return &LifecycleError{Kind: ErrorJournal, Err: err}
		}
		return activeErr
	}
	if err != nil {
		// journal 保存失败：文件可能已写盘，但游标不能报成功。
		return &LifecycleError{Kind: ErrorJournal, Err: err}
	}
	c.emitOperationSnapshot(workspaceID, operationID, PhaseJournalCommitted, func(event *LifecycleEvent) {
		event.Files = outcome.FileCount
		event.AppliedFiles = outcome.Applied
		event.Cursor = outcome.Cursor
	})
	reporter.final()
	c.reportTimings(workspaceID, outcome, pulling, time.Since(pageStart))
	if len(outcome.Failures) > 0 {
		return &LifecycleError{Kind: ErrorApply, Err: fmt.Errorf("写盘失败 %d 个：%s", len(outcome.Failures), outcome.Failures[0].Err)}
	}

	for _, conflict := range outcome.ReportConflicts() {
		_ = c.sendOperationReport(workspaceID, operationID, "sync.conflict", map[string]any{
			"workspace_id": workspaceID,
			"path":         conflict["path"],
			"reason":       conflict["reason"],
		})
	}
	if err := c.reportOperation(workspaceID, operationID, cursor, outcome); err != nil {
		return err
	}
	applied := outcome.Cursor
	if cursor.AfterChangeSetID > applied {
		applied = cursor.AfterChangeSetID
	}
	c.emitOperationSnapshot(workspaceID, operationID, PhasePageApplied, func(event *LifecycleEvent) {
		event.HasMore = hasMore
		event.Files = outcome.FileCount
		event.AppliedFiles = outcome.Applied
		event.Cursor = applied
	})
	more, _ := c.completePage(workspaceID, operationID, outcome.FileCount, outcome.Applied, applied, hasMore)
	// 续页与合并通知复用同一 operation 所有权；只有无后续工作的最终 applied 才完成。
	if more {
		return c.pullWithTrigger(ctx, workspaceID, "", "continuation")
	}
	return nil
}

// reportTimings 输出四段耗时（FR-P-01）。pulling 只在本页由 Pull 发起时才有值。
func (c *Client) reportTimings(workspaceID string, outcome ApplyOutcome, pulling, total time.Duration) {
	if c.OnTimings == nil {
		return
	}
	timings := outcome.Timings
	timings.Pulling = pulling
	c.OnTimings(workspaceID, timings, total, outcome.FileCount)
}

// report 回报 sync.applied。
//
// applied_cursor 取"本次包内最大 change-set"与"本地游标"的较大者：
// 只有尾巴行的包（MaxChangeSetID=0）不该让游标倒退。
//
// workspace_id 是必填的：云端用它定位是哪台设备的哪个项目（同一台设备可以
// 同步多个项目，而 sync.applied 里没有别的东西能区分）。漏了它云端只能报
// "缺少 workspace_id"，而 daemon 侧看不到这条错误。
func (c *Client) report(workspaceID string, cursor WireCursor, outcome ApplyOutcome) error {
	return c.sendReport("sync.applied", appliedReportPayload(workspaceID, cursor, outcome))
}

func (c *Client) reportOperation(workspaceID string, operationID uint64, cursor WireCursor, outcome ApplyOutcome) error {
	return c.sendOperationReport(workspaceID, operationID, "sync.applied", appliedReportPayload(workspaceID, cursor, outcome))
}

func appliedReportPayload(workspaceID string, cursor WireCursor, outcome ApplyOutcome) map[string]any {
	applied := outcome.Cursor
	if cursor.AfterChangeSetID > applied {
		applied = cursor.AfterChangeSetID
	}
	conflicts := make([]map[string]string, 0, len(outcome.Conflicts))
	for _, conflict := range outcome.Conflicts {
		conflicts = append(conflicts, map[string]string{
			"path":   conflict.Path,
			"reason": string(conflict.Reason),
		})
	}
	return map[string]any{
		"workspace_id":   workspaceID,
		"applied_cursor": applied,
		"conflicts":      conflicts,
		"skipped":        outcome.Skipped,
	}
}

// sendReport 向云端发一条回报消息；连接已断时返回错误而不是静默丢弃。
func (c *Client) sendReport(messageType string, payload map[string]any) error {
	c.mu.Lock()
	sender := c.sender
	c.mu.Unlock()
	if sender == nil {
		return wrapLifecycleError(ErrorTransport, fmt.Errorf("连接已断开，无法回报 %s", messageType))
	}
	return wrapLifecycleError(ErrorTransport, sender.Send(messageType, payload))
}

func (c *Client) sendOperationReport(workspaceID string, operationID uint64, messageType string, payload map[string]any) error {
	c.mu.Lock()
	if _, active := c.activeTaskLocked(workspaceID, operationID); !active {
		inactiveErr := c.operationInactiveErrLocked(c.tasks[workspaceID], workspaceID)
		c.mu.Unlock()
		return inactiveErr
	}
	sender := c.sender
	c.mu.Unlock()
	if sender == nil {
		return wrapLifecycleError(ErrorTransport, fmt.Errorf("连接已断开，无法回报 %s", messageType))
	}
	return wrapLifecycleError(ErrorTransport, sender.Send(messageType, payload))
}

// ackMissing 回报缺片。
//
// workspace_id 与 batch_id 都要带：云端用前者定位项目，用后者定位批次。
// 只带 batch_id 时云端能重发分片却不知道往哪个会话记，ACK 会静默失效。
func (c *Client) ackMissing(workspaceID, batchID string, missing []int) error {
	if len(missing) == 0 {
		return nil
	}
	return c.sendReport("sync.batch.ack", map[string]any{
		"workspace_id": workspaceID,
		"batch_id":     batchID,
		"missing_seqs": missing,
	})
}

// sendBatchComplete 回报整包已收齐且哈希校验通过（协议 §4.3）。
// 必须在写盘与 sync.applied 之前发出，云端据此区分"收到了但写盘失败"。
func (c *Client) sendBatchComplete(workspaceID, batchID, packageHash string, operationID uint64) error {
	if batchID == "" {
		return nil
	}
	if err := c.sendOperationReport(workspaceID, operationID, "sync.batch.complete", map[string]any{
		"workspace_id": workspaceID,
		"batch_id":     batchID,
		"package_hash": packageHash,
	}); err != nil {
		return err
	}
	c.emitOperation(workspaceID, operationID, PhaseBatchComplete)
	return nil
}

func payloadSHA256(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// acquireTarget 把当前 operation 绑定到规范目录，防止同目录跨 workspace 并发写。
func (c *Client) acquireTarget(workspaceID, localPath string) (string, error) {
	c.mu.Lock()
	task := c.tasks[workspaceID]
	if task == nil {
		task = c.newTaskLocked(workspaceID, "batch")
	}
	operationID := task.id
	c.mu.Unlock()
	return c.reserveOperationTarget(workspaceID, localPath, operationID)
}

func (c *Client) acquireOperationTarget(workspaceID, localPath string, operationID uint64) (string, error) {
	return c.reserveOperationTarget(workspaceID, localPath, operationID)
}

func (c *Client) reserveTarget(workspaceID, localPath string) (string, error) {
	task := c.taskFor(workspaceID)
	if task == nil {
		return "", fmt.Errorf("workspace %s: %w", workspaceID, ErrSyncBusy)
	}
	return c.reserveOperationTarget(workspaceID, localPath, task.id)
}

func (c *Client) reserveOperationTarget(workspaceID, localPath string, operationID uint64) (string, error) {
	dirKey, err := dirlock.Canonicalize(localPath)
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	task := c.tasks[workspaceID]
	if task == nil || task.id != operationID || task.failed || task.detached || task.timedOut {
		return "", fmt.Errorf("workspace %s: %w", workspaceID, ErrSyncBusy)
	}
	if holder, locked := c.activeDirs[dirKey]; locked && holder != task.id {
		holderID := ""
		for id, candidate := range c.tasks {
			if candidate.id == holder {
				holderID = id
				break
			}
		}
		return "", fmt.Errorf("目录锁忙：workspace %s 与 workspace %s 指向同一目录 %s: %w",
			workspaceID, holderID, localPath, ErrSyncBusy)
	}
	if task.dirKey != "" && task.dirKey != dirKey {
		return "", fmt.Errorf("workspace %s 的活动目录发生变化: %w", workspaceID, ErrSyncBusy)
	}
	task.dirKey = dirKey
	c.activeDirs[dirKey] = task.id
	return dirKey, nil
}

func (c *Client) releaseTarget(workspaceID, dirKey string) {
	task := c.taskFor(workspaceID)
	if task != nil {
		c.releaseOperationTarget(workspaceID, dirKey, task.id)
	}
}

func (c *Client) releaseOperationTarget(workspaceID, dirKey string, operationID uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	task := c.tasks[workspaceID]
	if task != nil && task.id == operationID && dirKey != "" && c.activeDirs[dirKey] == task.id {
		delete(c.activeDirs, dirKey)
	}
}
