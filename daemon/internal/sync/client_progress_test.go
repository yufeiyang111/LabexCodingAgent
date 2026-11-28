// client_progress_test.go 进度限流与分段计时的测试。
package sync

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/applier"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/journal"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/transport"
)

// TestProgressIsThrottledAndComplete 进度消息限流且终帧走到 total（FR-P-02、AC-P-02）。
//
// 300 个小文件在 250ms 内写完：逐文件上报会产生 300 条 sync.progress，
// 限流后写盘阶段只应有寥寥几条，且最后一条 applied == total。
func TestProgressIsThrottledAndComplete(t *testing.T) {
	client, sender, _ := newTestClient(t, applier.PolicyStrict)
	files := make([]WireFileEntry, 0, 300)
	for i := 0; i < 300; i++ {
		files = append(files, WireFileEntry{
			ChangeID: fmt.Sprintf("c%d", i), ChangeSetID: 1, RelativePath: fmt.Sprintf("f/%03d.txt", i),
			ChangeType: "create", BeforeExisted: false, AfterExisted: true, AfterContent: journal.StringPtr("x"),
		})
	}
	batchStart := time.Now()
	if err := client.HandleMessage(context.Background(), "sync.batch",
		singleFrameEnvelope(t, packageJSON(t, 1, files), false)); err != nil {
		t.Fatalf("HandleMessage: %v", err)
	}
	batchElapsed := time.Since(batchStart)

	var phases []string
	var last map[string]any
	for _, message := range sender.messagesFor("sync.progress") {
		phase, _ := message["phase"].(string)
		phases = append(phases, phase)
		last = message
	}
	applying := 0
	for _, phase := range phases {
		if phase == "applying" {
			applying++
		}
	}
	// 扣除终帧（设计上不受限流，必发 1 条）后核算写盘期节流速率：
	// 在 Linux/快盘上 300 个小文件可在 <250ms 内写完，此时只发出 1 条终帧；
	// 无论盘速快慢，扣除唯一终帧后的节流发送速率都不得超过 FR-P-02 的 4 条/秒。
	if applying == 0 {
		t.Fatalf("写盘阶段应有进度消息，实际 %v", phases)
	}
	elapsedSec := batchElapsed.Seconds()
	if elapsedSec <= 0 {
		elapsedSec = 1e-6
	}
	throttledRate := float64(applying-1) / elapsedSec
	if applying > 1 && throttledRate > 4.2 {
		t.Fatalf("写盘阶段节流消息 (%d-1) 条 / %.3fs = %.1f 条/秒，超过 FR-P-02 的 4 条/秒", applying, elapsedSec, throttledRate)
	}
	if applying >= 300 {
		t.Fatalf("300 文件产生了 %d 条进度，限流没有生效", applying)
	}
	// 阶段顺序：verifying 一定在 applying 之前。
	if phases[0] != "verifying" {
		t.Fatalf("第一条进度应是 verifying，实际 %v", phases)
	}
	if last["applied"] != float64(300) || last["total"] != float64(300) {
		t.Fatalf("终帧应为 300/300，实际 %v/%v", last["applied"], last["total"])
	}
}

// TestProgressThrottleFloor 限流间隔是下限：间隔内只发第一条，过了间隔才发下一条。
func TestProgressThrottleFloor(t *testing.T) {
	client, sender, _ := newTestClient(t, applier.PolicyStrict)
	reporter := client.newProgressReporter("42", 150*time.Millisecond)
	for i := 1; i <= 50; i++ {
		reporter.event(applier.ProgressEvent{Applied: i, Total: 50, Path: "a.txt"})
	}
	if got := reporter.sentCount(); got != 1 {
		t.Fatalf("间隔内 50 次事件应只发 1 条，实际 %d", got)
	}
	time.Sleep(180 * time.Millisecond)
	reporter.event(applier.ProgressEvent{Applied: 51, Total: 50, Path: "a.txt"})
	if got := reporter.sentCount(); got != 2 {
		t.Fatalf("过了间隔应再发 1 条，实际 %d", got)
	}
	if got := sender.countOf("sync.progress"); got != 2 {
		t.Fatalf("连接上应有 2 条 sync.progress，实际 %d", got)
	}
}

// TestTimingsReportedPerPhase 四段耗时齐全（FR-P-01、AC-P-01）。
func TestTimingsReportedPerPhase(t *testing.T) {
	client, _, _ := newTestClient(t, applier.PolicyStrict)
	var mu sync.Mutex
	var lines []string
	var seen []PhaseTimings
	client.OnTimings = func(workspaceID string, timings PhaseTimings, total time.Duration, files int) {
		mu.Lock()
		defer mu.Unlock()
		lines = append(lines, TimingsLine(workspaceID, files, timings, total))
		seen = append(seen, timings)
	}

	notify, _ := json.Marshal(map[string]any{"workspace_id": "42"})
	if err := client.HandleMessage(context.Background(), "sync.notify", notify); err != nil {
		t.Fatalf("notify: %v", err)
	}
	// 模拟网络往返：pulling 段是"发出 pull → 载荷到达"的间隔。
	// Windows 的时钟粒度可能让微秒级间隔量成 0，所以这里等一个可测量的时长。
	time.Sleep(20 * time.Millisecond)
	files := []WireFileEntry{{
		ChangeID: "c1", ChangeSetID: 1, RelativePath: "a.txt", ChangeType: "create",
		BeforeExisted: false, AfterExisted: true, AfterContent: journal.StringPtr("a\n"),
	}}
	if err := client.HandleMessage(context.Background(), "sync.batch",
		singleFrameEnvelope(t, packageJSON(t, 1, files), false)); err != nil {
		t.Fatalf("batch: %v", err)
	}

	if len(seen) != 1 {
		t.Fatalf("应报告 1 次耗时，实际 %d", len(seen))
	}
	timings := seen[0]
	// pulling 覆盖上面那次等待；applying 与 journal 必须有值。
	// verifying 可能极快（Windows 时钟粒度），允许为 0。
	if timings.Pulling < 15*time.Millisecond {
		t.Fatalf("pulling 段应 ≥ 15ms，实际 %v", timings.Pulling)
	}
	if timings.Applying <= 0 || timings.Journal <= 0 {
		t.Fatalf("applying/journal 段为 0：%+v", timings)
	}
	if !strings.HasPrefix(lines[0], "SYNC_TIMINGS workspace=42 files=1 ") {
		t.Fatalf("日志行格式不对：%s", lines[0])
	}
	for _, field := range []string{"pulling_ms=", "verifying_ms=", "applying_ms=", "journal_ms=", "total_ms="} {
		if !strings.Contains(lines[0], field) {
			t.Fatalf("日志行缺字段 %s：%s", field, lines[0])
		}
	}
}

func splitForTest(t *testing.T, workspaceID, batchID string, payload []byte) []transport.ChunkFrame {
	t.Helper()
	frames, err := transport.SplitChunks(workspaceID, batchID, payload, transport.DefaultTransportLimits())
	if err != nil {
		t.Fatalf("SplitChunks: %v", err)
	}
	if len(frames) < 2 {
		t.Fatalf("测试数据应切成多片，实际 %d 片", len(frames))
	}
	return frames
}
