package applier

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/journal"
)

// 三种冲突策略的行为（FR-C-02）。
// 核心：strict 阻断整批、skip 继续但跳过冲突文件、overwrite 覆盖但保留 journal 标记。

func newTestBatch(t *testing.T) (*BatchApplier, string) {
	t.Helper()
	root := t.TempDir()
	return &BatchApplier{
		Applier: &Applier{Root: root},
		Journal: journal.NewJournal(),
		Limits:  DefaultLimits(),
		Policy:  PolicyStrict,
	}, root
}

func TestStrictPolicyBlocksOnConflict(t *testing.T) {
	b, root := newTestBatch(t)
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("LOCAL"), 0o644); err != nil {
		t.Fatal(err)
	}

	result := b.Apply([]ChangeSet{{
		ChangeSetID: 1,
		Files: []ChangeFile{
			{ChangeID: "1", ChangeSetID: 1, Path: "a.txt", ChangeType: "create",
				BeforeExisted: false, AfterContent: journal.StringPtr("CLOUD")},
		},
	}})

	if len(result.Conflicts) != 1 {
		t.Fatalf("应有 1 个冲突，实际 %d", len(result.Conflicts))
	}
	if result.Conflicts[0].Reason != ReasonLocalOccupied {
		t.Fatalf("冲突原因应为 local-occupied，实际 %s", result.Conflicts[0].Reason)
	}
	if result.Cursor != 0 {
		t.Fatalf("冲突时游标不应推进，实际 %d", result.Cursor)
	}
	if got := readFile(t, root, "a.txt"); got != "LOCAL" {
		t.Fatalf("本地文件被改动：%q", got)
	}
}

func TestOverwritePolicyBypassesConflict(t *testing.T) {
	b, root := newTestBatch(t)
	b.Policy = PolicyOverwrite
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("LOCAL"), 0o644); err != nil {
		t.Fatal(err)
	}

	result := b.Apply([]ChangeSet{{
		ChangeSetID: 1,
		Files: []ChangeFile{
			{ChangeID: "1", ChangeSetID: 1, Path: "a.txt", ChangeType: "create",
				BeforeExisted: false, AfterContent: journal.StringPtr("CLOUD")},
		},
	}})

	if len(result.Conflicts) != 0 {
		t.Fatalf("overwrite 策略不应产生冲突，实际 %d", len(result.Conflicts))
	}
	if got := readFile(t, root, "a.txt"); got != "CLOUD" {
		t.Fatalf("应覆盖为 CLOUD，实际 %q", got)
	}
	if len(result.JournalEntries) != 1 || !result.JournalEntries[0].Overwritten {
		t.Fatal("journal 应标记 overwritten=true")
	}
}

func TestSkipPolicyContinuesPastConflict(t *testing.T) {
	b, root := newTestBatch(t)
	b.Policy = PolicySkip
	if err := os.WriteFile(filepath.Join(root, "conflict.txt"), []byte("LOCAL"), 0o644); err != nil {
		t.Fatal(err)
	}

	result := b.Apply([]ChangeSet{{
		ChangeSetID: 1,
		Files: []ChangeFile{
			{ChangeID: "1", ChangeSetID: 1, Path: "conflict.txt", ChangeType: "create",
				BeforeExisted: false, AfterContent: journal.StringPtr("CLOUD")},
			writeChange("ok.txt", "OK"),
		},
	}})

	if result.Applied != 1 {
		t.Fatalf("skip 策略应继续写其它文件，实际写了 %d", result.Applied)
	}
	if got := readFile(t, root, "ok.txt"); got != "OK" {
		t.Fatalf("ok.txt = %q", got)
	}
	// 冲突文件保持不变
	if got := readFile(t, root, "conflict.txt"); got != "LOCAL" {
		t.Fatalf("冲突文件被改动：%q", got)
	}
}

// probe-unknown 是唯一连 overwrite 也不能绕过的冲突。
func TestOverwriteCannotBypassProbeUnknown(t *testing.T) {
	b, root := newTestBatch(t)
	b.Policy = PolicyOverwrite
	// 非法路径在读本地状态时失败 → probe-unknown
	result := b.Apply([]ChangeSet{{
		ChangeSetID: 1,
		Files: []ChangeFile{
			{ChangeID: "1", ChangeSetID: 1, Path: "../escape.txt", ChangeType: "create",
				BeforeExisted: false, AfterContent: journal.StringPtr("EVIL")},
		},
	}})

	if len(result.Conflicts) != 1 {
		t.Fatalf("应有 1 个冲突，实际 %d", len(result.Conflicts))
	}
	if result.Conflicts[0].Reason != ReasonProbeUnknown {
		t.Fatalf("应为 probe-unknown，实际 %s", result.Conflicts[0].Reason)
	}
	if result.Applied != 0 {
		t.Fatalf("不应写任何文件，实际 %d", result.Applied)
	}
	// 确认没有在根目录外产生文件
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "escape.txt")); err == nil {
		t.Fatal("文件逃出了根目录")
	}
}

// 非法策略名必须回落 strict，不能变成"什么都不检查"。
func TestInvalidPolicyFallsBackToStrict(t *testing.T) {
	b, root := newTestBatch(t)
	b.Policy = "yolo"
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("LOCAL"), 0o644); err != nil {
		t.Fatal(err)
	}

	result := b.Apply([]ChangeSet{{
		ChangeSetID: 1,
		Files: []ChangeFile{
			{ChangeID: "1", ChangeSetID: 1, Path: "a.txt", ChangeType: "create",
				BeforeExisted: false, AfterContent: journal.StringPtr("CLOUD")},
		},
	}})

	if len(result.Conflicts) != 1 {
		t.Fatalf("非法策略应回落 strict 并产生冲突，实际冲突数 %d", len(result.Conflicts))
	}
	if got := readFile(t, root, "a.txt"); got != "LOCAL" {
		t.Fatalf("本地文件不应被覆盖：%q", got)
	}
}

// 同一路径只有一条冲突记录，即使服务端给了多条变更行。
func TestConflictRecordedOncePerPath(t *testing.T) {
	b, root := newTestBatch(t)
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("LOCAL"), 0o644); err != nil {
		t.Fatal(err)
	}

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

	if len(result.Conflicts) != 1 {
		t.Fatalf("同一路径应只记 1 个冲突，实际 %d", len(result.Conflicts))
	}
}
