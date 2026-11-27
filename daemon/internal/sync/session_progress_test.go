// session_progress_test.go 进度与分段计时的测试。
package sync

import (
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/applier"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/journal"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/transport"
)

// TestApplyPackageProgressReachesTotal 进度必须能走到 total。
//
// 分母是包内条目数，跳过/冲突/已应用也算"处理过"：否则一个 200 条删除变更
// 落在空目录的批次会永远停在 13%，而实际上它早就做完了。
func TestApplyPackageProgressReachesTotal(t *testing.T) {
	root, stateDir := newWorkspaceFixture(t)
	engine := NewEngine(applier.DefaultLimits(), transport.DefaultTransportLimits())
	ws, err := engine.OpenWorkspace(42, root, stateDir, applier.PolicyStrict)
	if err != nil {
		t.Fatalf("OpenWorkspace: %v", err)
	}
	writeFile(t, filepath.Join(root, "same.txt"), "SAME\n")
	// 已应用集合（1 条）+ 新集合：1 写、1 删除落在不存在的文件（跳过）、
	// 1 个本地已是目标内容（跳过）、同路径两条修改（合并成 1 写）。
	ws.Journal.Cursor = 1
	pkg := WirePackage{WorkspaceID: "42", RawChangeSets: []WireChangeSet{
		{ChangeSetID: 1, Files: []WireFileEntry{{
			ChangeID: "c0", ChangeSetID: 1, RelativePath: "old.txt", ChangeType: "create", AfterContent: journal.StringPtr("x"),
		}}},
		{ChangeSetID: 2, Files: []WireFileEntry{
			{ChangeID: "c1", ChangeSetID: 2, RelativePath: "a.txt", ChangeType: "create", AfterContent: journal.StringPtr("a\n")},
			{ChangeID: "c2", ChangeSetID: 2, RelativePath: "gone.txt", ChangeType: "delete"},
			{ChangeID: "c3", ChangeSetID: 2, RelativePath: "same.txt", ChangeType: "modify",
				BeforeExisted: true, AfterContent: journal.StringPtr("SAME\n")},
			{ChangeID: "c4", ChangeSetID: 2, RelativePath: "b.txt", ChangeType: "create", AfterContent: journal.StringPtr("v1\n")},
			{ChangeID: "c5", ChangeSetID: 2, RelativePath: "b.txt", ChangeType: "modify",
				BeforeExisted: true, AfterContent: journal.StringPtr("v2\n")},
		}},
	}}

	var mu sync.Mutex
	var events []applier.ProgressEvent
	outcome, err := engine.ApplyPackage(ws, pkg, TailCursor{}, func(ev applier.ProgressEvent) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	})
	if err != nil {
		t.Fatalf("ApplyPackage: %v", err)
	}
	if len(events) == 0 {
		t.Fatal("应产生进度事件")
	}
	last := events[len(events)-1]
	if last.Total != 6 || last.Applied != 6 {
		t.Fatalf("终态进度 = %d/%d，期望 6/6", last.Applied, last.Total)
	}
	// 单调不减：并发分片下计数不能倒退。
	seen := 0
	for _, ev := range events {
		if ev.Applied < seen {
			t.Fatalf("进度倒退：%d → %d", seen, ev.Applied)
		}
		seen = ev.Applied
	}
	if outcome.Applied != 2 {
		t.Fatalf("applied = %d，期望 2（a.txt 一次、b.txt 两条合并成一次；old.txt 已应用不写）", outcome.Applied)
	}
	// 四段计时里写盘侧三段必须被记录（pulling 由网络层补齐，这里为 0）。
	if outcome.Timings.Journal <= 0 {
		t.Fatalf("journal 段耗时未被记录：%+v", outcome.Timings)
	}
	if outcome.Timings.Verifying+outcome.Timings.Applying <= 0 {
		t.Fatalf("verifying/applying 段耗时未被记录：%+v", outcome.Timings)
	}
}

// TestTimingsLineFormat 固定格式，供脚本解析（FR-P-01）。
func TestTimingsLineFormat(t *testing.T) {
	line := TimingsLine("42", 73, PhaseTimings{
		Pulling: 120 * time.Millisecond, Verifying: 45 * time.Millisecond,
		Applying: 380 * time.Millisecond, Journal: 12 * time.Millisecond,
	}, 600*time.Millisecond)
	want := "SYNC_TIMINGS workspace=42 files=73 pulling_ms=120 verifying_ms=45 applying_ms=380 journal_ms=12 total_ms=600"
	if line != want {
		t.Fatalf("格式漂移：\n got %s\nwant %s", line, want)
	}
}
