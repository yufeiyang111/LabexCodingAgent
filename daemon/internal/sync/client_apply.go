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
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/dirlock"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/transport"
)

// applyDownload 走 HTTP 通道取包。
func (c *Client) applyDownload(ctx context.Context, workspaceID, batchID string,
	cursor WireCursor, hasMore bool, ticket transport.DownloadTicket, packageHash string) error {
	if c.Downloader == nil {
		return fmt.Errorf("http-download 通道需要 Downloader，本机未配置")
	}
	if packageHash != "" && ticket.PackageHash != "" && packageHash != ticket.PackageHash {
		return fmt.Errorf("票据哈希 %s 与信封哈希 %s 不一致", ticket.PackageHash, packageHash)
	}
	if err := os.MkdirAll(filepath.Join(c.StateDir, "downloads"), 0o755); err != nil {
		return fmt.Errorf("create download dir: %w", err)
	}
	dest := filepath.Join(c.StateDir, "downloads", batchID+".json")
	if _, err := c.Downloader.Fetch(ctx, ticket, dest); err != nil {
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
	if err := c.sendBatchComplete(workspaceID, batchID, reportHash); err != nil {
		return err
	}
	if err := c.applyPayload(ctx, workspaceID, cursor, raw, hasMore); err != nil {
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
	raw []byte, hasMore bool) error {
	binding, ok := c.bindingOf(workspaceID)
	if !ok {
		return fmt.Errorf("workspace %s 未绑定本地目录", workspaceID)
	}
	dirKey, lockErr := c.acquireTarget(workspaceID, binding.LocalPath)
	if lockErr != nil {
		return lockErr
	}
	// 占用只覆盖"处理这一页"的过程。续拉请求发出后即释放：下一页的分片
	// 会在读循环里回到同一个 workspace，而那时本函数早已返回——
	// 若把占用拖到整条同步结束，第二页会被判成"正在同步中"并丢掉。
	defer c.releaseTarget(workspaceID, dirKey)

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

	reporter := c.newProgressReporter(workspaceID, c.Engine.Limits.ProgressMinInterval)
	reporter.phase("verifying", 0, pkg.FileCount(), "", 0)
	tail := TailCursor{UpdateTime: cursor.TailUpdateTime, ChangeID: cursor.TailChangeID}
	outcome, err := c.Engine.ApplyPackage(ws, pkg, tail, reporter.event)
	if err != nil {
		// journal 保存失败：文件可能已写盘，但游标不能报成功。
		return err
	}
	reporter.final()
	c.reportTimings(workspaceID, outcome, pulling, time.Since(pageStart))
	if len(outcome.Failures) > 0 {
		return fmt.Errorf("写盘失败 %d 个：%s", len(outcome.Failures), outcome.Failures[0].Err)
	}

	for _, conflict := range outcome.ReportConflicts() {
		_ = c.sendReport("sync.conflict", map[string]any{
			"workspace_id": workspaceID,
			"path":         conflict["path"],
			"reason":       conflict["reason"],
		})
	}
	if err := c.report(workspaceID, cursor, outcome); err != nil {
		return err
	}
	// 还有下一页就立刻续拉：一次 sync.notify 只推进一页，而超过 limit 的项目
	// 会停在"已同步一部分"，且云端不会再发通知——用户看到的是永远差最后一批。
	if hasMore {
		return c.Pull(ctx, workspaceID)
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
	return c.sendReport("sync.applied", map[string]any{
		"workspace_id":   workspaceID,
		"applied_cursor": applied,
		"conflicts":      conflicts,
		"skipped":        outcome.Skipped,
	})
}

// sendReport 向云端发一条回报消息；连接已断时返回错误而不是静默丢弃。
func (c *Client) sendReport(messageType string, payload map[string]any) error {
	c.mu.Lock()
	sender := c.sender
	c.mu.Unlock()
	if sender == nil {
		return fmt.Errorf("连接已断开，无法回报 %s", messageType)
	}
	return sender.Send(messageType, payload)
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
func (c *Client) sendBatchComplete(workspaceID, batchID, packageHash string) error {
	if batchID == "" {
		return nil
	}
	return c.sendReport("sync.batch.complete", map[string]any{
		"workspace_id": workspaceID,
		"batch_id":     batchID,
		"package_hash": packageHash,
	})
}

func payloadSHA256(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// acquireTarget 同时占用 workspace 单飞槽位与规范化目录槽位（FR-T-08）。
func (c *Client) acquireTarget(workspaceID, localPath string) (string, error) {
	dirKey, err := dirlock.Canonicalize(localPath)
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, busy := c.active[workspaceID]; busy {
		return "", fmt.Errorf("workspace %s 正在同步中", workspaceID)
	}
	if holder, locked := c.activeDirs[dirKey]; locked {
		return "", fmt.Errorf("目录锁忙：workspace %s 与 workspace %s 指向同一目录 %s",
			workspaceID, holder, localPath)
	}
	c.active[workspaceID] = struct{}{}
	c.activeDirs[dirKey] = workspaceID
	return dirKey, nil
}

func (c *Client) releaseTarget(workspaceID, dirKey string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.active, workspaceID)
	if dirKey != "" && c.activeDirs[dirKey] == workspaceID {
		delete(c.activeDirs, dirKey)
	}
}
