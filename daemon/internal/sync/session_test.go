package sync

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/applier"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/journal"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/transport"
)

// TestParsePackageMapsWireFields 固定线格式到应用层的映射。
//
// 这条测试防的是"字段名悄悄改成 camelCase 之后解出零值"：
// 零值不会报错，只会让 beforeContent 变成 nil，于是所有 modify 都被
// 判成"基线缺失"，表现为"全部文件都冲突"。
func TestParsePackageMapsWireFields(t *testing.T) {
	before := "old\n"
	after := "new\n"
	raw := []byte(`{
		"workspaceId": "42",
		"projectId": 42,
		"afterChangeSetId": 7,
		"changeSets": [{
			"changeSetId": 7, "taskId": 3, "status": "applied", "updateTime": "2026-11-24T10:00:00",
			"files": [{
				"changeId": "c1", "changeSetId": 7, "relativePath": "src/app.js",
				"changeType": "modify", "status": "applied",
				"beforeExisted": true, "afterExisted": true,
				"beforeTruncated": false, "afterTruncated": false,
				"beforeContent": "old\n", "afterContent": "new\n",
				"updateTime": "2026-11-24T10:00:00"
			}]
		}],
		"changedFiles": [{
			"changeId": "c2", "changeSetId": 5, "relativePath": "README.md",
			"changeType": "modify", "status": "applied",
			"beforeExisted": true, "afterExisted": true,
			"afterContent": "tail\n", "beforeContent": null
		}],
		"hasMore": true, "hasMoreChangedFiles": false
	}`)

	pkg, err := ParsePackage(raw)
	if err != nil {
		t.Fatalf("ParsePackage: %v", err)
	}
	if pkg.WorkspaceID != "42" || pkg.ProjectID != 42 {
		t.Fatalf("workspace/project = %q/%d", pkg.WorkspaceID, pkg.ProjectID)
	}
	if !pkg.HasMore {
		t.Fatal("hasMore 应被解析")
	}
	if got := pkg.FileCount(); got != 2 {
		t.Fatalf("fileCount = %d，期望 2（集合内 1 + 尾巴 1）", got)
	}

	sets := pkg.ChangeSets()
	if len(sets) != 1 || len(sets[0].Files) != 1 {
		t.Fatalf("changeSets = %+v", sets)
	}
	file := sets[0].Files[0]
	if file.Path != "src/app.js" || file.ChangeType != "modify" {
		t.Fatalf("file = %+v", file)
	}
	if file.BeforeContent == nil || *file.BeforeContent != before {
		t.Fatalf("beforeContent = %v", file.BeforeContent)
	}
	if file.AfterContent == nil || *file.AfterContent != after {
		t.Fatalf("afterContent = %v", file.AfterContent)
	}

	tail := pkg.TailFiles()
	if len(tail) != 1 {
		t.Fatalf("tail = %+v", tail)
	}
	// nil 与空串是两个不同的事实：JSON 里的 null 必须解成 nil，
	// 而不是空串——否则"没有基线"会被当成"基线是空文件"。
	if tail[0].BeforeContent != nil {
		t.Fatalf("beforeContent 为 null 时应是 nil，实际 %q", *tail[0].BeforeContent)
	}
	if tail[0].AfterContent == nil || *tail[0].AfterContent != "tail\n" {
		t.Fatalf("tail afterContent = %v", tail[0].AfterContent)
	}
}

// TestParsePackageAcceptsEmptyBatch 空包是合法结果，不是错误。
func TestParsePackageAcceptsEmptyBatch(t *testing.T) {
	pkg, err := ParsePackage([]byte(`{"workspaceId":"42","changeSets":[],"changedFiles":[]}`))
	if err != nil {
		t.Fatalf("空包不应报错：%v", err)
	}
	if pkg.FileCount() != 0 {
		t.Fatalf("fileCount = %d", pkg.FileCount())
	}
	if len(pkg.ChangeSets()) != 0 {
		t.Fatalf("changeSets = %+v", pkg.ChangeSets())
	}
}

// TestApplyPackageWritesAndAdvancesCursor 端到端：包 → 磁盘 → 游标。
func TestApplyPackageWritesAndAdvancesCursor(t *testing.T) {
	root, stateDir := newWorkspaceFixture(t)
	engine := NewEngine(applier.DefaultLimits(), transport.DefaultTransportLimits())
	ws, err := engine.OpenWorkspace(42, root, stateDir, applier.PolicyStrict)
	if err != nil {
		t.Fatalf("OpenWorkspace: %v", err)
	}

	pkg := WirePackage{
		WorkspaceID: "42",
		ProjectID:   42,
		AfterCursor: 3,
		RawChangeSets: []WireChangeSet{{
			ChangeSetID: 3,
			Status:      "applied",
			Files: []WireFileEntry{
				{ChangeID: "c1", ChangeSetID: 3, RelativePath: "src/app.js", ChangeType: "create",
					BeforeExisted: false, AfterExisted: true, AfterContent: journal.StringPtr("console.log(1)\n")},
				{ChangeID: "c2", ChangeSetID: 3, RelativePath: "src/util/date.js", ChangeType: "create",
					BeforeExisted: false, AfterExisted: true, AfterContent: journal.StringPtr("export const x = 1\n")},
			},
		}},
	}

	outcome, err := engine.ApplyPackage(ws, pkg, TailCursor{}, nil)
	if err != nil {
		t.Fatalf("ApplyPackage: %v", err)
	}
	if outcome.Applied != 2 {
		t.Fatalf("applied = %d，期望 2", outcome.Applied)
	}
	if outcome.Cursor != 3 {
		t.Fatalf("cursor = %d，期望 3", outcome.Cursor)
	}
	assertFile(t, filepath.Join(root, "src", "app.js"), "console.log(1)\n")
	assertFile(t, filepath.Join(root, "src", "util", "date.js"), "export const x = 1\n")

	// 游标必须落盘：重启后不能重放整批历史。
	reopened, err := engine.OpenWorkspace(42, root, stateDir, applier.PolicyStrict)
	if err != nil {
		t.Fatalf("重新打开: %v", err)
	}
	if reopened.Journal.Cursor != 3 {
		t.Fatalf("重启后 cursor = %d，期望 3", reopened.Journal.Cursor)
	}
}

// TestApplyPackageAppliesTailWithoutAdvancingCursor 尾巴行必须写盘但不推进游标。
func TestApplyPackageAppliesTailWithoutAdvancingCursor(t *testing.T) {
	root, stateDir := newWorkspaceFixture(t)
	engine := NewEngine(applier.DefaultLimits(), transport.DefaultTransportLimits())
	ws, err := engine.OpenWorkspace(42, root, stateDir, applier.PolicyStrict)
	if err != nil {
		t.Fatalf("OpenWorkspace: %v", err)
	}
	writeFile(t, filepath.Join(root, "README.md"), "v1\n")

	// 游标已经在 5：这条尾巴行属于"早已应用过的集合"，内容被追加了。
	ws.Journal.Cursor = 5
	pkg := WirePackage{
		WorkspaceID: "42",
		RawChangedFile: []WireFileEntry{{
			ChangeID: "c9", ChangeSetID: 4, RelativePath: "README.md", ChangeType: "modify",
			BeforeExisted: true, AfterExisted: true,
			BeforeContent: journal.StringPtr("v1\n"), AfterContent: journal.StringPtr("v2\n"),
		}},
	}

	outcome, err := engine.ApplyPackage(ws, pkg, TailCursor{UpdateTime: "2026-11-24T10:00:00"}, nil)
	if err != nil {
		t.Fatalf("ApplyPackage: %v", err)
	}
	if outcome.Applied != 1 {
		t.Fatalf("applied = %d，期望 1（尾巴行也要写盘）", outcome.Applied)
	}
	if outcome.Cursor != 5 {
		t.Fatalf("cursor = %d，期望保持 5（尾巴行不推进游标）", outcome.Cursor)
	}
	assertFile(t, filepath.Join(root, "README.md"), "v2\n")

	// 尾巴续拉点与条目在同一次落盘里提交，重启后必须还在。
	reopened, err := engine.OpenWorkspace(42, root, stateDir, applier.PolicyStrict)
	if err != nil {
		t.Fatalf("重新打开: %v", err)
	}
	if reopened.Journal.TailUpdateTime != "2026-11-24T10:00:00" {
		t.Fatalf("tailUpdateTime = %q", reopened.Journal.TailUpdateTime)
	}
}

// TestApplyPackageKeepsTailCursorOnFailure 有失败时尾巴续拉点不得推进。
//
// 推进意味着"这些行都处理过了"；中途失败时推进会让没写成功的行永久消失——
// 它们下次不会再被服务端返回。这是比"重复交付"严重得多的方向。
func TestApplyPackageKeepsTailCursorOnFailure(t *testing.T) {
	root, stateDir := newWorkspaceFixture(t)
	engine := NewEngine(applier.DefaultLimits(), transport.DefaultTransportLimits())
	ws, err := engine.OpenWorkspace(42, root, stateDir, applier.PolicyStrict)
	if err != nil {
		t.Fatalf("OpenWorkspace: %v", err)
	}
	ws.Journal.TailUpdateTime = "2026-11-24T09:00:00"
	// 冲突阻断：本地文件被改过，strict 策略下集合不写。
	writeFile(t, filepath.Join(root, "a.txt"), "LOCAL\n")
	pkg := WirePackage{WorkspaceID: "42", RawChangeSets: []WireChangeSet{{
		ChangeSetID: 1,
		Files: []WireFileEntry{{
			ChangeID: "c1", ChangeSetID: 1, RelativePath: "a.txt", ChangeType: "modify",
			BeforeExisted: true, BeforeContent: journal.StringPtr("BASE\n"), AfterContent: journal.StringPtr("NEW\n"),
		}},
	}}}

	if _, err := engine.ApplyPackage(ws, pkg, TailCursor{UpdateTime: "2026-11-24T10:00:00"}, nil); err != nil {
		t.Fatalf("ApplyPackage: %v", err)
	}
	reopened, err := engine.OpenWorkspace(42, root, stateDir, applier.PolicyStrict)
	if err != nil {
		t.Fatalf("重新打开: %v", err)
	}
	if reopened.Journal.TailUpdateTime != "2026-11-24T09:00:00" {
		t.Fatalf("有冲突时续拉点不应推进，实际 %q", reopened.Journal.TailUpdateTime)
	}
}

// TestApplyPackageRejectsUnsafePath 路径安全在应用整包时同样生效。
//
// 拒绝发生在"读本地状态"这一步：ResolveTarget 拒绝越界路径 → 判定为
// probe-unknown（不可判断）→ strict 策略阻断整个集合。归到这个原因码而不是
// 新增一个"unsafe-path"，是因为两条既有测试（applier_batch_test /
// applier_policy_test）已经把"不可判断"固定成"任何策略都不得绕过"，
// 而越界路径正属于这一类。
func TestApplyPackageRejectsUnsafePath(t *testing.T) {
	root, stateDir := newWorkspaceFixture(t)
	engine := NewEngine(applier.DefaultLimits(), transport.DefaultTransportLimits())
	ws, err := engine.OpenWorkspace(42, root, stateDir, applier.PolicyStrict)
	if err != nil {
		t.Fatalf("OpenWorkspace: %v", err)
	}
	pkg := WirePackage{
		WorkspaceID: "42",
		RawChangeSets: []WireChangeSet{{
			ChangeSetID: 1,
			Files: []WireFileEntry{{
				ChangeID: "bad", ChangeSetID: 1, RelativePath: "../../etc/passwd",
				ChangeType: "create", AfterContent: journal.StringPtr("pwn\n"),
			}},
		}},
	}
	outcome, err := engine.ApplyPackage(ws, pkg, TailCursor{}, nil)
	if err != nil {
		t.Fatalf("ApplyPackage 不应因非法路径返回错误（应记入冲突）：%v", err)
	}
	if outcome.Applied != 0 {
		t.Fatalf("非法路径不得写盘，applied = %d", outcome.Applied)
	}
	if len(outcome.Conflicts) != 1 {
		t.Fatalf("应有 1 个冲突，实际 %d", len(outcome.Conflicts))
	}
	if outcome.Conflicts[0].Reason != applier.ReasonProbeUnknown {
		t.Fatalf("原因应为 probe-unknown，实际 %s", outcome.Conflicts[0].Reason)
	}
	if outcome.Cursor != 0 {
		t.Fatalf("被阻断的集合不得推进游标，实际 %d", outcome.Cursor)
	}
	if _, statErr := os.Stat(filepath.Join(filepath.Dir(root), "etc", "passwd")); statErr == nil {
		t.Fatal("文件逃出了工作目录")
	}
}

// TestParseChunkFrameUsesSnakeCase 分片帧的字段是 snake_case。
//
// 这条断言对应一个真实缺陷：Java record 默认输出 camelCase，
// 而 Go 侧按 snake_case 解析。两边都"能编译、能跑"，只是 batch_id 解出空串，
// 于是所有分片都被判成"未知批次"并要求整批重发。
func TestParseChunkFrameUsesSnakeCase(t *testing.T) {
	payload := `{"workspace_id":"42","batch_id":"cs3-100","seq":1,"total":2,
		"data":"aGVsbG8=","checksum":"3610a686"}`
	var frame transport.ChunkFrame
	if err := json.Unmarshal([]byte(payload), &frame); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if frame.WorkspaceID != "42" || frame.BatchID != "cs3-100" {
		t.Fatalf("workspace/batch = %q/%q（字段名不匹配会解出空串）", frame.WorkspaceID, frame.BatchID)
	}
	decoded, err := base64.StdEncoding.DecodeString(frame.Data)
	if err != nil || string(decoded) != "hello" {
		t.Fatalf("data = %q, err = %v", decoded, err)
	}
}

// newWorkspaceFixture 建一个空工作目录与状态目录。
func newWorkspaceFixture(t *testing.T) (root string, stateDir string) {
	t.Helper()
	base := t.TempDir()
	root = filepath.Join(base, "work")
	stateDir = filepath.Join(base, "state")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("mkdir root: %v", err)
	}
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		t.Fatalf("mkdir state: %v", err)
	}
	return root, stateDir
}

func assertFile(t *testing.T, path, want string) {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取 %s: %v", path, err)
	}
	if string(content) != want {
		t.Fatalf("%s 内容 = %q，期望 %q", path, content, want)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("写入 %s: %v", path, err)
	}
}

func TestReadWorkspaceCursorReflectsPersistedJournalAndEmptyDefault(t *testing.T) {
	root, stateDir := newWorkspaceFixture(t)
	cursor, err := ReadWorkspaceCursor(stateDir, 42)
	if err != nil {
		t.Fatalf("ReadWorkspaceCursor empty: %v", err)
	}
	if cursor != 0 {
		t.Fatalf("empty workspace cursor = %d, want 0", cursor)
	}

	engine := NewEngine(applier.DefaultLimits(), transport.DefaultTransportLimits())
	ws, err := engine.OpenWorkspace(42, root, stateDir, applier.PolicyStrict)
	if err != nil {
		t.Fatalf("OpenWorkspace: %v", err)
	}
	after := "hello\n"
	pkg := WirePackage{
		WorkspaceID: "42",
		ProjectID:   42,
		AfterCursor: 7,
		RawChangeSets: []WireChangeSet{{
			ChangeSetID: 7,
			Status:      "applied",
			Files: []WireFileEntry{{
				ChangeID:     "c-7",
				ChangeSetID:  7,
				RelativePath: "a.txt",
				ChangeType:   "create",
				Status:       "applied",
				AfterExisted: true,
				AfterContent: &after,
			}},
		}},
	}
	if _, err := engine.ApplyPackage(ws, pkg, TailCursor{}, nil); err != nil {
		t.Fatalf("ApplyPackage: %v", err)
	}
	got, err := ReadWorkspaceCursor(stateDir, 42)
	if err != nil {
		t.Fatalf("ReadWorkspaceCursor after apply: %v", err)
	}
	if got != 7 {
		t.Fatalf("ReadWorkspaceCursor = %d, want 7", got)
	}
}
