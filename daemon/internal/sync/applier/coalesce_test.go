package applier

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/journal"
)

// 合并语义（syncStepCoalescing.js 的对应实现）。
//
// 最关键的一条：回退基态必须取自**第一条**变更之前，
// 不能用中间版本——否则回退会把文件恢复到某个中间态。

// 同一批次内同一路径多次修改：后一步的"基"必须是前一步的结果。
func TestSamePathMultipleChangesInOneBatch(t *testing.T) {
	b, root := newTestBatch(t)
	result := b.Apply([]ChangeSet{{
		ChangeSetID: 1,
		Files: []ChangeFile{
			{ChangeID: "1", ChangeSetID: 1, Path: "a.txt", ChangeType: "create",
				BeforeExisted: false, AfterContent: journal.StringPtr("V1")},
			{ChangeID: "2", ChangeSetID: 1, Path: "a.txt", ChangeType: "modify",
				BeforeExisted: true, BeforeContent: journal.StringPtr("V1"), AfterContent: journal.StringPtr("V2")},
			{ChangeID: "3", ChangeSetID: 1, Path: "a.txt", ChangeType: "modify",
				BeforeExisted: true, BeforeContent: journal.StringPtr("V2"), AfterContent: journal.StringPtr("V3")},
		},
	}})

	if len(result.Failures) != 0 {
		t.Fatalf("不应失败：%v", result.Failures)
	}
	if got := readFile(t, root, "a.txt"); got != "V3" {
		t.Fatalf("最终内容应为 V3，实际 %q", got)
	}
	if result.Applied != 1 {
		t.Fatalf("合并后应只写 1 次，实际 %d", result.Applied)
	}
	if result.Cursor != 1 {
		t.Fatalf("游标应推进到 1，实际 %d", result.Cursor)
	}
}

// 合并的基态必须来自第一次变更之前，否则回退会丢内容。
func TestCoalesceKeepsOriginalBaseline(t *testing.T) {
	b, root := newTestBatch(t)
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("ORIGINAL"), 0o644); err != nil {
		t.Fatal(err)
	}

	result := b.Apply([]ChangeSet{{
		ChangeSetID: 1,
		Files: []ChangeFile{
			{ChangeID: "1", ChangeSetID: 1, Path: "a.txt", ChangeType: "modify",
				BeforeExisted: true, BeforeContent: journal.StringPtr("ORIGINAL"), AfterContent: journal.StringPtr("V2")},
			{ChangeID: "2", ChangeSetID: 1, Path: "a.txt", ChangeType: "modify",
				BeforeExisted: true, BeforeContent: journal.StringPtr("V2"), AfterContent: journal.StringPtr("V3")},
		},
	}})

	if len(result.Failures) != 0 {
		t.Fatalf("不应失败：%v", result.Failures)
	}
	if len(result.JournalEntries) != 1 {
		t.Fatalf("合并后应有 1 条 journal 条目，实际 %d", len(result.JournalEntries))
	}
	entry := result.JournalEntries[0]
	if entry.PreviousContent == nil || *entry.PreviousContent != "ORIGINAL" {
		t.Fatalf("基态应保留 ORIGINAL，实际 %v", entry.PreviousContent)
	}
	if entry.AppliedContent == nil || *entry.AppliedContent != "V3" {
		t.Fatalf("应用态应为 V3，实际 %v", entry.AppliedContent)
	}
}

// 新建后又删除：净效果为零，不产生磁盘操作。
func TestCoalesceCreateThenDeleteIsNoOp(t *testing.T) {
	b, root := newTestBatch(t)
	result := b.Apply([]ChangeSet{{
		ChangeSetID: 1,
		Files: []ChangeFile{
			{ChangeID: "1", ChangeSetID: 1, Path: "temp.txt", ChangeType: "create",
				BeforeExisted: false, AfterContent: journal.StringPtr("TEMP")},
			{ChangeID: "2", ChangeSetID: 1, Path: "temp.txt", ChangeType: "delete",
				BeforeExisted: true, BeforeContent: journal.StringPtr("TEMP")},
		},
	}})

	if len(result.Failures) != 0 {
		t.Fatalf("不应失败：%v", result.Failures)
	}
	if result.Applied != 0 {
		t.Fatalf("净效果为零，不应写盘，实际 %d", result.Applied)
	}
	if _, err := os.Stat(filepath.Join(root, "temp.txt")); err == nil {
		t.Fatal("文件不应存在")
	}
	if result.Cursor != 1 {
		t.Fatalf("游标仍应推进，实际 %d", result.Cursor)
	}
}

// 已存在的文件被删除后又重建：最终内容是新内容，基态是删除前的内容。
func TestCoalesceDeleteThenRecreate(t *testing.T) {
	b, root := newTestBatch(t)
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("ORIGINAL"), 0o644); err != nil {
		t.Fatal(err)
	}

	result := b.Apply([]ChangeSet{{
		ChangeSetID: 1,
		Files: []ChangeFile{
			{ChangeID: "1", ChangeSetID: 1, Path: "a.txt", ChangeType: "delete",
				BeforeExisted: true, BeforeContent: journal.StringPtr("ORIGINAL")},
			{ChangeID: "2", ChangeSetID: 1, Path: "a.txt", ChangeType: "create",
				BeforeExisted: false, AfterContent: journal.StringPtr("NEW")},
		},
	}})

	if len(result.Failures) != 0 {
		t.Fatalf("不应失败：%v", result.Failures)
	}
	if got := readFile(t, root, "a.txt"); got != "NEW" {
		t.Fatalf("最终内容应为 NEW，实际 %q", got)
	}
	if len(result.JournalEntries) != 1 {
		t.Fatalf("应合并为 1 条，实际 %d", len(result.JournalEntries))
	}
	entry := result.JournalEntries[0]
	if entry.PreviousContent == nil || *entry.PreviousContent != "ORIGINAL" {
		t.Fatalf("基态应为 ORIGINAL，实际 %v", entry.PreviousContent)
	}
}

// 纯函数级测试：合并本身的行为。
func TestCoalesceStepsPure(t *testing.T) {
	steps := []plannedStep{
		{path: "a.txt", op: "write", content: []byte("V1"), baselineExisted: false},
		{path: "b.txt", op: "write", content: []byte("B")},
		{path: "a.txt", op: "write", content: []byte("V2"), baselineExisted: false},
	}
	out, removed := coalesceSteps(steps)

	if len(out) != 2 {
		t.Fatalf("应合并为 2 步，实际 %d", len(out))
	}
	if removed != 1 {
		t.Fatalf("应移除 1 条，实际 %d", removed)
	}
	// 顺序按首次出现
	if out[0].path != "a.txt" || out[1].path != "b.txt" {
		t.Fatalf("顺序应为 a,b，实际 %s,%s", out[0].path, out[1].path)
	}
	// 目标取最后一次
	if string(out[0].content) != "V2" {
		t.Fatalf("a.txt 内容应为 V2，实际 %s", out[0].content)
	}
	if out[0].coalescedCount != 2 {
		t.Fatalf("a.txt 应记录覆盖 2 条，实际 %d", out[0].coalescedCount)
	}
}

func TestCoalesceEmptyInput(t *testing.T) {
	out, removed := coalesceSteps(nil)
	if len(out) != 0 || removed != 0 {
		t.Fatalf("空输入应返回空结果，实际 %d 步 / %d 移除", len(out), removed)
	}
}

// 40 次链式修改：合并成 1 次写入，基态保持 seed。
func TestCoalesceLongChain(t *testing.T) {
	b, root := newTestBatch(t)
	if err := os.WriteFile(filepath.Join(root, "hot.txt"), []byte("seed"), 0o644); err != nil {
		t.Fatal(err)
	}

	files := make([]ChangeFile, 40)
	previous := "seed"
	for i := range files {
		next := "V" + itoa(i)
		files[i] = ChangeFile{
			ChangeID: "c" + itoa(i), ChangeSetID: 1, Path: "hot.txt",
			ChangeType: "modify", BeforeExisted: true,
			BeforeContent: journal.StringPtr(previous), AfterContent: journal.StringPtr(next),
		}
		previous = next
	}

	result := b.Apply([]ChangeSet{{ChangeSetID: 1, Files: files}})
	if len(result.Failures) != 0 {
		t.Fatalf("不应失败：%v", result.Failures)
	}
	if len(result.Conflicts) != 0 {
		t.Fatalf("链式修改不应产生冲突：%+v", result.Conflicts)
	}
	if got := readFile(t, root, "hot.txt"); got != "V39" {
		t.Fatalf("最终内容应为 V39，实际 %q", got)
	}
	if result.Applied != 1 {
		t.Fatalf("应合并为 1 次写入，实际 %d", result.Applied)
	}
	if len(result.JournalEntries) != 1 {
		t.Fatalf("应有 1 条 journal，实际 %d", len(result.JournalEntries))
	}
	if entry := result.JournalEntries[0]; entry.PreviousContent == nil || *entry.PreviousContent != "seed" {
		t.Fatalf("基态应为 seed，实际 %v", entry.PreviousContent)
	}
}

// 合并必须取**第一条**的基线。为让这一点可测，需要一个"后续步骤的
// baseline 与第一条不同"的构造：纯函数测试里直接给不同的 baseline。
func TestCoalesceUsesFirstBaseline(t *testing.T) {
	first := "ORIGINAL"
	second := "INTERMEDIATE"

	steps := []plannedStep{
		{
			path: "a.txt", op: "write", content: []byte("V2"),
			baselineExisted: true, baselineContent: &first,
		},
		{
			path: "a.txt", op: "write", content: []byte("V3"),
			baselineExisted: true, baselineContent: &second,
		},
	}
	out, _ := coalesceSteps(steps)
	if len(out) != 1 {
		t.Fatalf("应合并为 1 步，实际 %d", len(out))
	}
	if out[0].baselineContent == nil || *out[0].baselineContent != "ORIGINAL" {
		t.Fatalf("基态必须取自第一条（ORIGINAL），实际 %v", out[0].baselineContent)
	}
	if string(out[0].content) != "V3" {
		t.Fatalf("目标应取自最后一条（V3），实际 %s", out[0].content)
	}
}

// itoa 避免为测试引入 strconv 依赖。
func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	digits := make([]byte, 0, 4)
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}
