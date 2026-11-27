// client_progress.go 把进度事件变成限流后的 sync.progress（FR-P-02），并输出分段耗时（FR-P-01）。
//
// 限流放在发送侧而不是接收侧：73 文件的批次在 1 秒内会产生 70 多条事件，
// 全部发出去只会占连接——网页按 1–2 次/秒轮询 status，多出来的全部丢弃。
package sync

import (
	"fmt"
	"sync"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/applier"
)

// progressReporter 是一个 workspace 一次同步的进度发送器。
//
// event 会被多个分片 goroutine 并发调用，所以内部持锁；锁内只做判断与快照，
// 真正的发送在锁外（sendReport 会去拿 Client 的锁，嵌套会死锁）。
type progressReporter struct {
	client      *Client
	workspaceID string
	minInterval time.Duration

	mu          sync.Mutex
	lastSent    time.Time
	lastApplied int
	total       int
	lastPath    string
	sent        int
}

// TimingsLine 是 FR-P-01 要求的固定格式日志行，字段顺序与名称不得改动（供脚本解析）。
func TimingsLine(workspaceID string, files int, t PhaseTimings, total time.Duration) string {
	return fmt.Sprintf("SYNC_TIMINGS workspace=%s files=%d pulling_ms=%d verifying_ms=%d applying_ms=%d journal_ms=%d total_ms=%d",
		workspaceID, files,
		t.Pulling.Milliseconds(), t.Verifying.Milliseconds(),
		t.Applying.Milliseconds(), t.Journal.Milliseconds(), total.Milliseconds())
}

func (c *Client) newProgressReporter(workspaceID string, minInterval time.Duration) *progressReporter {
	if minInterval <= 0 {
		minInterval = applier.DefaultLimits().ProgressMinInterval
	}
	return &progressReporter{client: c, workspaceID: workspaceID, minInterval: minInterval}
}

// phase 发一条阶段消息。阶段切换不受限流：一次同步只有几条。
func (r *progressReporter) phase(name string, applied, total int, path string, changeSetID int64) {
	r.mu.Lock()
	r.lastApplied, r.total = applied, total
	if path != "" {
		r.lastPath = path
	}
	r.lastSent = time.Now()
	r.sent++
	r.mu.Unlock()
	_ = r.client.sendReport("sync.progress", map[string]any{
		"workspace_id": r.workspaceID,
		"changeset_id": changeSetID,
		"applied":      applied,
		"total":        total,
		"current_path": path,
		"phase":        name,
	})
}

// event 处理一条进度事件：距上一条不足 minInterval 就只记不发。
func (r *progressReporter) event(ev applier.ProgressEvent) {
	r.mu.Lock()
	r.lastApplied, r.total = ev.Applied, ev.Total
	if ev.Path != "" {
		r.lastPath = ev.Path
	}
	now := time.Now()
	if now.Sub(r.lastSent) < r.minInterval {
		r.mu.Unlock()
		return
	}
	r.lastSent = now
	r.sent++
	applied, total, path := r.lastApplied, r.total, r.lastPath
	workspaceID := r.workspaceID
	r.mu.Unlock()
	_ = r.client.sendReport("sync.progress", map[string]any{
		"workspace_id": workspaceID,
		"changeset_id": ev.ChangeSetID,
		"applied":      applied,
		"total":        total,
		"current_path": path,
		"phase":        "applying",
	})
}

// final 发终帧：不受限流，且 applied 取最终值——否则最后 250ms 内写完的文件
// 永远不会出现在进度里，网页会停在 97% 然后直接跳到"完成"。
func (r *progressReporter) final() {
	r.mu.Lock()
	r.lastSent = time.Now()
	r.sent++
	applied, total, path := r.lastApplied, r.total, r.lastPath
	workspaceID := r.workspaceID
	r.mu.Unlock()
	_ = r.client.sendReport("sync.progress", map[string]any{
		"workspace_id": workspaceID,
		"applied":      applied,
		"total":        total,
		"current_path": path,
		"phase":        "applying",
	})
}

// sentCount 是已发出的 sync.progress 条数，供测试断言限流。
func (r *progressReporter) sentCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sent
}

// setTotal 在解析出包之后设置分母。pulling 阶段还不知道有多少文件，分母为 0。
func (r *progressReporter) setTotal(total int) {
	r.mu.Lock()
	r.total = total
	r.mu.Unlock()
}
