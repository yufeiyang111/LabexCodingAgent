package applier

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/journal"
)

// 回退（FR-C-05）：整体预检 → 逆序执行 → 全部成功才裁剪。

func TestRollbackRestoresPreviousContent(t *testing.T) {
	b, root := newTestBatch(t)
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("ORIGINAL"), 0o644); err != nil {
		t.Fatal(err)
	}

	apply := b.Apply([]ChangeSet{{
		ChangeSetID: 1,
		Files: []ChangeFile{{
			ChangeID: "1", ChangeSetID: 1, Path: "a.txt", ChangeType: "modify",
			BeforeExisted: true, BeforeContent: journal.StringPtr("ORIGINAL"),
			AfterContent: journal.StringPtr("NEW"),
		}},
	}})
	if apply.Applied != 1 {
		t.Fatalf("应用失败：%+v", apply.Failures)
	}
	if got := readFile(t, root, "a.txt"); got != "NEW" {
		t.Fatalf("应用后应为 NEW，实际 %q", got)
	}

	result, err := b.Rollback(0)
	if err != nil {
		t.Fatalf("回退失败：%v", err)
	}
	if result.RolledBack != 1 {
		t.Fatalf("应回退 1 步，实际 %d", result.RolledBack)
	}
	if got := readFile(t, root, "a.txt"); got != "ORIGINAL" {
		t.Fatalf("回退后应为 ORIGINAL，实际 %q", got)
	}
	if !result.JournalTrimmed {
		t.Fatal("journal 应被裁剪")
	}
	if len(b.Journal.Entries) != 0 {
		t.Fatalf("回退后 journal 应为空，实际 %d 条", len(b.Journal.Entries))
	}
}

// 同步新建的文件，回退时应该删除。
func TestRollbackDeletesCreatedFile(t *testing.T) {
	b, root := newTestBatch(t)
	b.Apply([]ChangeSet{{
		ChangeSetID: 1,
		Files:       []ChangeFile{writeChange("new.txt", "CONTENT")},
	}})

	if _, err := os.Stat(filepath.Join(root, "new.txt")); err != nil {
		t.Fatal("文件应已创建")
	}

	if _, err := b.Rollback(0); err != nil {
		t.Fatalf("回退失败：%v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "new.txt")); err == nil {
		t.Fatal("回退后文件应被删除")
	}
}

// 同步删除的文件，回退时应该恢复。
func TestRollbackRestoresDeletedFile(t *testing.T) {
	b, root := newTestBatch(t)
	if err := os.WriteFile(filepath.Join(root, "gone.txt"), []byte("ORIGINAL"), 0o644); err != nil {
		t.Fatal(err)
	}

	b.Apply([]ChangeSet{{
		ChangeSetID: 1,
		Files: []ChangeFile{{
			ChangeID: "1", ChangeSetID: 1, Path: "gone.txt", ChangeType: "delete",
			BeforeExisted: true, BeforeContent: journal.StringPtr("ORIGINAL"),
		}},
	}})
	if _, err := os.Stat(filepath.Join(root, "gone.txt")); err == nil {
		t.Fatal("文件应已删除")
	}

	if _, err := b.Rollback(0); err != nil {
		t.Fatalf("回退失败：%v", err)
	}
	if got := readFile(t, root, "gone.txt"); got != "ORIGINAL" {
		t.Fatalf("应恢复为 ORIGINAL，实际 %q", got)
	}
}

// 预检失败必须零写入：这是回退最重要的不变量。
func TestRollbackPreflightFailureWritesNothing(t *testing.T) {
	b, root := newTestBatch(t)

	b.Apply([]ChangeSet{{
		ChangeSetID: 1,
		Files: []ChangeFile{
			writeChange("a.txt", "A-CONTENT"),
			writeChange("b.txt", "B-CONTENT"),
		},
	}})

	// 用户改动了其中一个文件
	if err := os.WriteFile(filepath.Join(root, "b.txt"), []byte("USER-EDIT"), 0o644); err != nil {
		t.Fatal(err)
	}

	result, err := b.Rollback(0)
	if err == nil {
		t.Fatal("预检应失败")
	}
	if !errors.Is(err, ErrRollbackPreflight) {
		t.Fatalf("错误应为 ErrRollbackPreflight，实际：%v", err)
	}
	if len(result.Mismatches) == 0 {
		t.Fatal("应报告不匹配")
	}
	if result.RolledBack != 0 {
		t.Fatalf("预检失败不应回退任何文件，实际 %d", result.RolledBack)
	}

	// 关键：a.txt 也不能被动过
	if got := readFile(t, root, "a.txt"); got != "A-CONTENT" {
		t.Fatalf("预检失败时其它文件不能被动：a.txt = %q", got)
	}
	if got := readFile(t, root, "b.txt"); got != "USER-EDIT" {
		t.Fatalf("用户的修改不能被覆盖：b.txt = %q", got)
	}
	// journal 必须保留
	if len(b.Journal.Entries) != 2 {
		t.Fatalf("预检失败时 journal 不应裁剪，实际 %d 条", len(b.Journal.Entries))
	}
}

// 文件被删除也算不匹配（不是"已经回退过了"）。
func TestRollbackPreflightDetectsMissingFile(t *testing.T) {
	b, root := newTestBatch(t)
	b.Apply([]ChangeSet{{
		ChangeSetID: 1,
		Files:       []ChangeFile{writeChange("a.txt", "A")},
	}})
	if err := os.Remove(filepath.Join(root, "a.txt")); err != nil {
		t.Fatal(err)
	}

	result, err := b.Rollback(0)
	if err == nil {
		t.Fatal("文件消失应导致预检失败")
	}
	if len(result.Mismatches) != 1 || result.Mismatches[0].Reason != "missing-file" {
		t.Fatalf("应报告 missing-file，实际 %+v", result.Mismatches)
	}
}

// 回退顺序：最近的先回退。
func TestRollbackIsReverseOrder(t *testing.T) {
	b, root := newTestBatch(t)
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("ORIGINAL"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 两次修改同一文件
	b.Apply([]ChangeSet{
		{ChangeSetID: 1, Files: []ChangeFile{{
			ChangeID: "1", ChangeSetID: 1, Path: "a.txt", ChangeType: "modify",
			BeforeExisted: true, BeforeContent: journal.StringPtr("ORIGINAL"), AfterContent: journal.StringPtr("V2"),
		}}},
		{ChangeSetID: 2, Files: []ChangeFile{{
			ChangeID: "2", ChangeSetID: 2, Path: "a.txt", ChangeType: "modify",
			BeforeExisted: true, BeforeContent: journal.StringPtr("V2"), AfterContent: journal.StringPtr("V3"),
		}}},
	})

	if _, err := b.Rollback(1); err != nil {
		t.Fatalf("回退 1 步失败：%v", err)
	}
	// 只回退最近一次 → 回到 V2
	if got := readFile(t, root, "a.txt"); got != "V2" {
		t.Fatalf("回退 1 步后应为 V2，实际 %q", got)
	}
	if len(b.Journal.Entries) != 1 {
		t.Fatalf("应剩 1 条 journal，实际 %d", len(b.Journal.Entries))
	}
}

// 空 journal 回退是幂等的无操作。
func TestRollbackEmptyJournal(t *testing.T) {
	b, _ := newTestBatch(t)
	result, err := b.Rollback(0)
	if err != nil {
		t.Fatalf("空回退不应报错：%v", err)
	}
	if result.RolledBack != 0 {
		t.Fatalf("不应回退任何步骤，实际 %d", result.RolledBack)
	}
}

// 回退后游标必须回落，否则下次同步会跳过这些集合。
func TestRollbackRewindsCursor(t *testing.T) {
	b, _ := newTestBatch(t)
	b.Apply([]ChangeSet{
		{ChangeSetID: 1, Files: []ChangeFile{writeChange("a.txt", "A")}},
		{ChangeSetID: 2, Files: []ChangeFile{writeChange("b.txt", "B")}},
	})
	if b.Journal.Cursor != 2 {
		t.Fatalf("游标应为 2，实际 %d", b.Journal.Cursor)
	}

	if _, err := b.Rollback(0); err != nil {
		t.Fatalf("回退失败：%v", err)
	}
	if b.Journal.Cursor != 0 {
		t.Fatalf("回退后游标应归零，实际 %d", b.Journal.Cursor)
	}
}

// summarize 不能把整个文件塞进错误信息。
func TestSummarizeTruncatesLongContent(t *testing.T) {
	long := strings.Repeat("x", 10000)
	got := summarize(long)
	if len(got) > 200 {
		t.Fatalf("摘要过长：%d 字节", len(got))
	}
	if !strings.Contains(got, "10000") {
		t.Fatalf("摘要应包含原始长度：%s", got)
	}
}

// TestRollbackWorksWithCompressedJournal 验证经 gzip 持久化往返后的 journal 仍可完整回退。
func TestRollbackWorksWithCompressedJournal(t *testing.T) {
	b, root := newTestBatch(t)
	original := strings.Repeat("ORIGINAL-CONTENT-", 2000) // 约 34 KB
	updated := strings.Repeat("UPDATED-CONTENT-", 2000)

	if err := os.WriteFile(filepath.Join(root, "big.txt"), []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}

	b.Apply([]ChangeSet{{
		ChangeSetID: 1,
		Files: []ChangeFile{{
			ChangeID: "1", ChangeSetID: 1, Path: "big.txt", ChangeType: "modify",
			BeforeExisted: true, BeforeContent: journal.StringPtr(original),
			AfterContent: journal.StringPtr(updated),
		}},
	}})

	store := journal.NewJournalStore(filepath.Join(t.TempDir(), "journal.jsonl"))
	if err := store.Save(b.Journal); err != nil {
		t.Fatalf("Save: %v", err)
	}
	loaded, err := store.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	b.Journal = loaded

	if _, err := b.Rollback(0); err != nil {
		t.Fatalf("回退失败：%v", err)
	}
	if got := readFile(t, root, "big.txt"); got != original {
		t.Fatalf("回退后内容不一致：长度 %d vs %d", len(got), len(original))
	}
}
