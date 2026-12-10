package applier

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/journal"
)

// 批次应用的核心流程：写入、游标、幂等、删除、规模。
// 冲突策略在 applier_policy_test.go，合并语义在 coalesce_test.go。

func readFile(t *testing.T, root, rel string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		t.Fatalf("读取 %s 失败：%v", rel, err)
	}
	return string(content)
}

func writeChange(path string, after string) ChangeFile {
	return ChangeFile{
		ChangeID:      path,
		ChangeSetID:   1,
		Path:          path,
		ChangeType:    "create",
		BeforeExisted: false,
		AfterContent:  journal.StringPtr(after),
	}
}

func TestApplyWritesFiles(t *testing.T) {
	b, root := newTestBatch(t)
	result := b.Apply([]ChangeSet{{
		ChangeSetID: 1,
		Files: []ChangeFile{
			writeChange("a.txt", "AAA"),
			writeChange("dir/b.txt", "BBB"),
		},
	}})

	if len(result.Failures) != 0 {
		t.Fatalf("不应有失败：%v", result.Failures)
	}
	if result.Applied != 2 {
		t.Fatalf("applied = %d，期望 2", result.Applied)
	}
	if got := readFile(t, root, "a.txt"); got != "AAA" {
		t.Fatalf("a.txt = %q", got)
	}
	if got := readFile(t, root, "dir/b.txt"); got != "BBB" {
		t.Fatalf("dir/b.txt = %q", got)
	}
	if result.Cursor != 1 {
		t.Fatalf("cursor = %d，期望 1", result.Cursor)
	}
}

// 一个 change-set 中途失败 → 游标停在上一个完整集合。
func TestCursorStopsAtIncompleteChangeSet(t *testing.T) {
	b, _ := newTestBatch(t)

	first := b.Apply([]ChangeSet{{
		ChangeSetID: 1,
		Files:       []ChangeFile{writeChange("ok.txt", "OK")},
	}})
	if first.Cursor != 1 {
		t.Fatalf("第一个集合应推进到 1，实际 %d", first.Cursor)
	}

	// 第二个集合包含一个非法路径。
	// 非法路径在读本地状态时就失败 → 归为 probe-unknown（不可判断，任何策略都不得绕过），
	// strict 策略因此阻断整个集合。这正是期望行为：
	// 宁可一个文件都不写，也不要写一半之后留下无法解释的状态。
	second := b.Apply([]ChangeSet{{
		ChangeSetID: 2,
		Files: []ChangeFile{
			writeChange("good.txt", "GOOD"),
			writeChange("../escape.txt", "EVIL"),
		},
	}})

	if len(second.Conflicts) == 0 {
		t.Fatal("非法路径应产生冲突")
	}
	if second.Conflicts[0].Reason != ReasonProbeUnknown {
		t.Fatalf("非法路径应归为 probe-unknown，实际 %s", second.Conflicts[0].Reason)
	}
	if second.Cursor != 1 {
		t.Fatalf("游标应停在 1，实际 %d", second.Cursor)
	}
	if second.Applied != 0 {
		t.Fatalf("strict 策略下整批阻断，不应写任何文件，实际写了 %d", second.Applied)
	}
}

// 全部 skip 的集合也应推进游标（否则永远重试）。
func TestCursorAdvancesOnAllSkippedChangeSet(t *testing.T) {
	b, _ := newTestBatch(t)
	result := b.Apply([]ChangeSet{{
		ChangeSetID: 1,
		Files: []ChangeFile{{
			ChangeID: "x", ChangeSetID: 1, Path: "a.txt",
			ChangeType: "create", BeforeExisted: false,
			AfterContent: journal.StringPtr("A"),
			Status:       "rejected", // 不可应用状态 → skip
		}},
	}})
	if result.Cursor != 1 {
		t.Fatalf("全 skip 的集合应推进游标，实际 %d", result.Cursor)
	}
	if result.Applied != 0 {
		t.Fatalf("applied 应为 0，实际 %d", result.Applied)
	}
}

func TestIdempotentReapply(t *testing.T) {
	b, root := newTestBatch(t)
	sets := []ChangeSet{{
		ChangeSetID: 1,
		Files:       []ChangeFile{writeChange("a.txt", "V1")},
	}}

	first := b.Apply(sets)
	if first.Applied != 1 {
		t.Fatalf("首次应写 1 个文件，实际 %d", first.Applied)
	}

	// 同 change-set 再次投递：游标已 >= 1，应直接跳过
	second := b.Apply(sets)
	if second.Applied != 0 {
		t.Fatalf("重复投递不应再写盘，实际写了 %d", second.Applied)
	}
	if got := readFile(t, root, "a.txt"); got != "V1" {
		t.Fatalf("内容不应变化，实际 %q", got)
	}
}

func TestDeleteChangeRemovesFile(t *testing.T) {
	b, root := newTestBatch(t)
	if err := os.WriteFile(filepath.Join(root, "gone.txt"), []byte("OLD"), 0o644); err != nil {
		t.Fatal(err)
	}

	result := b.Apply([]ChangeSet{{
		ChangeSetID: 1,
		Files: []ChangeFile{{
			ChangeID: "1", ChangeSetID: 1, Path: "gone.txt", ChangeType: "delete",
			BeforeExisted: true, BeforeContent: journal.StringPtr("OLD"),
		}},
	}})

	if len(result.Failures) != 0 {
		t.Fatalf("不应失败：%v", result.Failures)
	}
	if _, err := os.Stat(filepath.Join(root, "gone.txt")); err == nil {
		t.Fatal("文件应被删除")
	}
}

// 未变更文件不动（FR-I-03）：mtime 与内容都不能变。
func TestUnchangedFilesNotTouched(t *testing.T) {
	b, root := newTestBatch(t)
	untouched := filepath.Join(root, "untouched.txt")
	if err := os.WriteFile(untouched, []byte("KEEP"), 0o644); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(untouched)
	if err != nil {
		t.Fatal(err)
	}

	b.Apply([]ChangeSet{{
		ChangeSetID: 1,
		Files:       []ChangeFile{writeChange("new.txt", "NEW")},
	}})

	after, err := os.Stat(untouched)
	if err != nil {
		t.Fatal(err)
	}
	if !before.ModTime().Equal(after.ModTime()) {
		t.Fatal("未变更文件的 mtime 不应改变")
	}
	if got := readFile(t, root, "untouched.txt"); got != "KEEP" {
		t.Fatalf("未变更文件内容被改动：%q", got)
	}
}

// 二进制内容不写盘：服务端存的是有损文本。
func TestBinaryContentIsSkipped(t *testing.T) {
	b, root := newTestBatch(t)
	binary := "abc\x00def"
	result := b.Apply([]ChangeSet{{
		ChangeSetID: 1,
		Files: []ChangeFile{{
			ChangeID: "1", ChangeSetID: 1, Path: "bin.dat", ChangeType: "create",
			BeforeExisted: false, AfterContent: &binary,
		}},
	}})

	if result.Applied != 0 {
		t.Fatalf("二进制内容不应写盘，实际 %d", result.Applied)
	}
	if len(result.Skipped) != 1 || result.Skipped[0].Reason != string(SkipBinaryContent) {
		t.Fatalf("应记录 binary-content 跳过，实际 %+v", result.Skipped)
	}
	if _, err := os.Stat(filepath.Join(root, "bin.dat")); err == nil {
		t.Fatal("二进制文件不应存在")
	}
	if result.Cursor != 1 {
		t.Fatalf("跳过不影响游标推进，实际 %d", result.Cursor)
	}
}

func TestApplyLargeBatch(t *testing.T) {
	b, root := newTestBatch(t)
	files := make([]ChangeFile, 200)
	for i := range files {
		files[i] = writeChange(fmt.Sprintf("src/mod%02d/f%03d.txt", i%7, i), fmt.Sprintf("content-%d", i))
	}

	result := b.Apply([]ChangeSet{{ChangeSetID: 1, Files: files}})
	if len(result.Failures) != 0 {
		t.Fatalf("不应失败：%v", result.Failures)
	}
	if result.Applied != 200 {
		t.Fatalf("applied = %d，期望 200", result.Applied)
	}
	for _, index := range []int{0, 99, 199} {
		rel := fmt.Sprintf("src/mod%02d/f%03d.txt", index%7, index)
		if got := readFile(t, root, rel); got != fmt.Sprintf("content-%d", index) {
			t.Fatalf("%s = %q", rel, got)
		}
	}
}

// 多 change-set 顺序应用，游标推进到最后一个。
func TestMultipleChangeSetsAdvanceCursor(t *testing.T) {
	b, root := newTestBatch(t)
	result := b.Apply([]ChangeSet{
		{ChangeSetID: 1, Files: []ChangeFile{writeChange("a.txt", "A")}},
		{ChangeSetID: 2, Files: []ChangeFile{writeChange("b.txt", "B")}},
		{ChangeSetID: 3, Files: []ChangeFile{writeChange("c.txt", "C")}},
	})

	if result.Cursor != 3 {
		t.Fatalf("游标应推进到 3，实际 %d", result.Cursor)
	}
	if len(result.CompletedChangeSets) != 3 {
		t.Fatalf("应有 3 个完成集合，实际 %d", len(result.CompletedChangeSets))
	}
	for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
		readFile(t, root, name)
	}
}

// 输入顺序打乱时仍按 changeSetId 升序应用。
func TestChangeSetsAppliedInIdOrder(t *testing.T) {
	b, _ := newTestBatch(t)
	result := b.Apply([]ChangeSet{
		{ChangeSetID: 3, Files: []ChangeFile{writeChange("c.txt", "C")}},
		{ChangeSetID: 1, Files: []ChangeFile{writeChange("a.txt", "A")}},
		{ChangeSetID: 2, Files: []ChangeFile{writeChange("b.txt", "B")}},
	})

	if result.Cursor != 3 {
		t.Fatalf("游标应为 3，实际 %d", result.Cursor)
	}
	if len(result.CompletedChangeSets) != 3 {
		t.Fatalf("应有 3 个完成集合，实际 %d", len(result.CompletedChangeSets))
	}
}

// 本地父路径被普通文件占位时：
// - create 写入必须在 Linux/Windows 一致进入 Write 并报出显式 ApplyFailure，不得在 Linux 静默卡在 probe-unknown；
// - delete 必须在 Linux/Windows 一致判为 already-absent 并正常跳过推进游标。
func TestApplyFileOccupiedParentMatchesAcrossPolicies(t *testing.T) {
	for _, policy := range []string{PolicyStrict, PolicyOverwrite} {
		t.Run("create_"+policy, func(t *testing.T) {
			b, root := newTestBatch(t)
			b.Policy = policy
			blocked := filepath.Join(root, "blocked")
			if err := os.Mkdir(blocked, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(blocked, "file"), []byte("keep"), 0o600); err != nil {
				t.Fatal(err)
			}

			result := b.Apply([]ChangeSet{{
				ChangeSetID: 1,
				Files:       []ChangeFile{writeChange(filepath.Join("blocked", "file", "child"), "NEW")},
			}})

			if len(result.Failures) != 1 {
				t.Fatalf("(%s) 父路径被文件占位写入必须报显式 ApplyFailure，实际 failures=%v conflicts=%v",
					policy, result.Failures, result.Conflicts)
			}
			if len(result.Conflicts) != 0 {
				t.Fatalf("(%s) 不得把可明确失败的目录占用静默报成冲突：%v", policy, result.Conflicts)
			}
			if result.Cursor != 0 || result.Applied != 0 {
				t.Fatalf("(%s) 失败时不应写盘或推进游标：applied=%d cursor=%d", policy, result.Applied, result.Cursor)
			}
		})
	}

	t.Run("delete", func(t *testing.T) {
		b, root := newTestBatch(t)
		blocked := filepath.Join(root, "blocked")
		if err := os.Mkdir(blocked, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(blocked, "file"), []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}

		result := b.Apply([]ChangeSet{{
			ChangeSetID: 1,
			Files: []ChangeFile{{
				ChangeID: "d1", ChangeSetID: 1, Path: filepath.Join("blocked", "file", "child"),
				ChangeType: "delete", BeforeExisted: true, BeforeContent: journal.StringPtr("OLD"),
			}},
		}})

		if len(result.Failures) != 0 || len(result.Conflicts) != 0 {
			t.Fatalf("删除不存在的占用子路径不应失败或冲突：failures=%v conflicts=%v", result.Failures, result.Conflicts)
		}
		if len(result.Skipped) != 1 || result.Skipped[0].Reason != string(SkipAlreadyAbsent) {
			t.Fatalf("应判为 already-absent 跳过，实际 %+v", result.Skipped)
		}
		if result.Cursor != 1 {
			t.Fatalf("全跳过后游标应推进到 1，实际 %d", result.Cursor)
		}
	})
}
