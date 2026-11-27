package applier

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/journal"
)

// 中断恢复（FR-C-06）：识别上次同步的残留状态。
//
// 四种状态的处理方式必须严格区分——自动"继续"或自动"回退"都会造成数据损失。

// journal 为空 → 干净。
func TestRecoveryCleanWhenJournalEmpty(t *testing.T) {
	b, _ := newTestBatch(t)
	report := b.DetectRecovery()
	if report.State != RecoveryClean {
		t.Fatalf("状态应为 clean，实际 %s", report.State)
	}
	if report.NeedsAttention() {
		t.Fatal("干净状态不需要用户介入")
	}
}

// 文件都写好了、只是游标没推进 → completed，可自动补记游标。
func TestRecoveryCompletedWhenAllFilesWritten(t *testing.T) {
	b, _ := newTestBatch(t)
	b.Apply([]ChangeSet{{
		ChangeSetID: 1,
		Files: []ChangeFile{
			writeChange("a.txt", "A"),
			writeChange("b.txt", "B"),
		},
	}})

	// 模拟"写盘成功但游标没持久化"：把游标退回 0。
	b.Journal.Cursor = 0

	report := b.DetectRecovery()
	if report.State != RecoveryCompleted {
		t.Fatalf("状态应为 completed，实际 %s（pending=%d verified=%d drifted=%d missing=%d）",
			report.State, report.PendingEntries, report.VerifiedEntries,
			len(report.DriftedPaths), len(report.MissingPaths))
	}
	if report.PendingEntries != 2 {
		t.Fatalf("应有 2 条未确认，实际 %d", report.PendingEntries)
	}
	if report.VerifiedEntries != 2 {
		t.Fatalf("应有 2 条已验证，实际 %d", report.VerifiedEntries)
	}
	if report.NeedsAttention() {
		t.Fatal("completed 不需要用户介入")
	}
}

// 只写了一部分 → partial，必须让用户选择。
func TestRecoveryPartialWhenSomeFilesDrifted(t *testing.T) {
	b, root := newTestBatch(t)
	b.Apply([]ChangeSet{{
		ChangeSetID: 1,
		Files: []ChangeFile{
			writeChange("a.txt", "A"),
			writeChange("b.txt", "B"),
		},
	}})
	b.Journal.Cursor = 0

	// 用户改了其中一个
	if err := os.WriteFile(filepath.Join(root, "b.txt"), []byte("USER-EDIT"), 0o644); err != nil {
		t.Fatal(err)
	}

	report := b.DetectRecovery()
	if report.State != RecoveryPartial {
		t.Fatalf("状态应为 partial，实际 %s", report.State)
	}
	if len(report.DriftedPaths) != 1 || report.DriftedPaths[0] != "b.txt" {
		t.Fatalf("应报告 b.txt 漂移，实际 %v", report.DriftedPaths)
	}
	if !report.NeedsAttention() {
		t.Fatal("partial 需要用户介入")
	}
}

// 文件消失也算未完成。
func TestRecoveryPartialWhenFileMissing(t *testing.T) {
	b, root := newTestBatch(t)
	b.Apply([]ChangeSet{{
		ChangeSetID: 1,
		Files:       []ChangeFile{writeChange("a.txt", "A")},
	}})
	b.Journal.Cursor = 0
	if err := os.Remove(filepath.Join(root, "a.txt")); err != nil {
		t.Fatal(err)
	}

	report := b.DetectRecovery()
	if report.State != RecoveryPartial {
		t.Fatalf("状态应为 partial，实际 %s", report.State)
	}
	if len(report.MissingPaths) != 1 {
		t.Fatalf("应报告 1 个缺失路径，实际 %v", report.MissingPaths)
	}
}

// CommitRecovery 只允许在 completed 状态下推进游标。
func TestCommitRecoveryRejectsNonCompletedState(t *testing.T) {
	b, root := newTestBatch(t)
	b.Apply([]ChangeSet{{
		ChangeSetID: 1,
		Files:       []ChangeFile{writeChange("a.txt", "A")},
	}})
	b.Journal.Cursor = 0
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("USER-EDIT"), 0o644); err != nil {
		t.Fatal(err)
	}

	report := b.DetectRecovery()
	if report.State != RecoveryPartial {
		t.Fatalf("前置条件错误：状态应为 partial，实际 %s", report.State)
	}
	if err := b.CommitRecovery(report); err == nil {
		t.Fatal("partial 状态下推进游标必须被拒绝")
	}
	if b.Journal.Cursor != 0 {
		t.Fatalf("游标不应改变，实际 %d", b.Journal.Cursor)
	}
}

// completed 状态下推进游标。
func TestCommitRecoveryAdvancesCursor(t *testing.T) {
	b, _ := newTestBatch(t)
	// 注意：必须让 ChangeFile.ChangeSetID 与 ChangeSet.ChangeSetID 一致。
	// writeChange 辅助函数固定写 1，直接用它会得到一个 id 不匹配的条目，
	// 让这条测试看起来通过但实际没验证到游标推进。
	b.Apply([]ChangeSet{{
		ChangeSetID: 3,
		Files: []ChangeFile{{
			ChangeID: "1", ChangeSetID: 3, Path: "a.txt",
			ChangeType: "create", BeforeExisted: false,
			AfterContent: journal.StringPtr("A"),
		}},
	}})
	b.Journal.Cursor = 0

	report := b.DetectRecovery()
	if report.State != RecoveryCompleted {
		t.Fatalf("状态应为 completed，实际 %s", report.State)
	}
	if report.MaxAppliedChangeSet != 3 {
		t.Fatalf("最大 change-set 应为 3，实际 %d", report.MaxAppliedChangeSet)
	}
	if err := b.CommitRecovery(report); err != nil {
		t.Fatalf("CommitRecovery 失败：%v", err)
	}
	if b.Journal.Cursor != 3 {
		t.Fatalf("游标应推进到 3，实际 %d", b.Journal.Cursor)
	}
}

// 临时文件必须被清理，且不碰正常文件。
func TestRecoveryCleansTempFiles(t *testing.T) {
	b, root := newTestBatch(t)
	b.Apply([]ChangeSet{{
		ChangeSetID: 1,
		Files:       []ChangeFile{writeChange("keep.txt", "KEEP")},
	}})
	// 模拟中断残留
	if err := os.WriteFile(filepath.Join(root, ".labex-orphan.tmp"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	report := b.DetectRecovery()
	if report.TempFilesRemoved != 1 {
		t.Fatalf("应清理 1 个临时文件，实际 %d", report.TempFilesRemoved)
	}
	if _, err := os.Stat(filepath.Join(root, "keep.txt")); err != nil {
		t.Fatal("正常文件被误删")
	}
}

// 描述文案必须能区分三种状态。
func TestRecoveryDescribe(t *testing.T) {
	cases := []RecoveryReport{
		{State: RecoveryClean},
		{State: RecoveryCompleted, VerifiedEntries: 5},
		{State: RecoveryPartial, PendingEntries: 10, VerifiedEntries: 7, DriftedPaths: []string{"a", "b"}, MissingPaths: []string{"c"}},
		{State: RecoveryUnverifiable, PendingEntries: 3},
	}
	seen := make(map[string]bool)
	for _, report := range cases {
		text := report.Describe()
		if text == "" {
			t.Fatalf("%s 状态没有描述", report.State)
		}
		if seen[text] {
			t.Fatalf("描述重复：%s", text)
		}
		seen[text] = true
	}
}

// IsTempFileName 的边界。
func TestIsTempFileName(t *testing.T) {
	cases := map[string]bool{
		".labex-123.tmp":     true,
		".labex-abc-def.tmp": true,
		".labex-123.txt":     false,
		"normal.tmp":         false,
		".labex-":            false,
		"labex-123.tmp":      false,
	}
	for name, expected := range cases {
		if got := IsTempFileName(name); got != expected {
			t.Errorf("IsTempFileName(%q) = %v，期望 %v", name, got, expected)
		}
	}
}
