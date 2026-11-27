package sync

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/applier"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/transport"
)

func dirlockSingleFrameEnvelope(t *testing.T, wsID string, cursor int64, raw []byte) json.RawMessage {
	t.Helper()
	env := map[string]any{
		"workspace_id":        wsID,
		"batch_id":            "batch-" + wsID + "-" + string(rune('a'+cursor)),
		"channel":             "wss-single-frame",
		"payload_bytes":       len(raw),
		"package_hash":        payloadSHA256(raw),
		"has_more":            false,
		"after_change_set_id": cursor,
		"next_cursor": map[string]any{
			"after_change_set_id": cursor,
		},
		"payload": base64.StdEncoding.EncodeToString(raw),
	}
	encoded, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

func packageForWorkspace(t *testing.T, wsID string, projectID int, cursor int64, path, content string) []byte {
	t.Helper()
	pkg := map[string]any{
		"workspaceId":         wsID,
		"projectId":           projectID,
		"afterChangeSetId":    cursor,
		"hasMore":             false,
		"hasMoreChangedFiles": false,
		"changeSets": []any{map[string]any{
			"changeSetId": cursor,
			"taskId":      nil,
			"status":      "applied",
			"updateTime":  "2026-11-27T10:00:00",
			"files": []any{map[string]any{
				"changeId":      "chg-" + wsID,
				"changeSetId":   cursor,
				"relativePath":  path,
				"changeType":    "create",
				"status":        "applied",
				"hasBefore":     false,
				"hasAfter":      true,
				"beforeContent": "",
				"afterContent":  content,
				"updateTime":    "2026-11-27T10:00:00",
			}},
		}},
		"changedFiles": []any{},
	}
	raw, err := json.Marshal(pkg)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// AC-T-08（进程内 Client 层）：同一目录跨两个不同 workspace 并发写盘必须被目录锁拒绝；
// 不同目录的两个 workspace 可以真正并发写盘互不阻塞。
func TestDirectoryLockRejectsSameDirAcrossWorkspacesAndRunsDistinctConcurrently(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	sharedDir := filepath.Join(root, "shared-dir")
	distinctDir := filepath.Join(root, "distinct-dir")
	if err := os.MkdirAll(sharedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(distinctDir, 0o755); err != nil {
		t.Fatal(err)
	}

	altSharedDir := sharedDir + string(os.PathSeparator) + "."
	if runtime.GOOS == "windows" {
		altSharedDir = strings.ToUpper(sharedDir) + "\\"
	}

	engine := NewEngine(applier.DefaultLimits(), transport.DefaultTransportLimits())
	client := NewClient(engine, stateDir, []Binding{
		{ProjectID: 42, LocalPath: sharedDir},
		{ProjectID: 43, LocalPath: altSharedDir},
		{ProjectID: 44, LocalPath: distinctDir},
	})
	sender := &fakeSender{}
	client.Attach(sender)

	// 1. 占用 workspace 42（规范目录 sharedDir）
	dirKey42, err := client.acquireTarget("42", sharedDir)
	if err != nil {
		t.Fatalf("acquireTarget 42 失败：%v", err)
	}

	// 2. workspace 43 指向等价规范路径 altSharedDir → 必须被目录锁拒绝
	if _, err := client.acquireTarget("43", altSharedDir); err == nil || !strings.Contains(err.Error(), "目录锁忙") {
		client.releaseTarget("42", dirKey42)
		t.Fatalf("不同 workspace 指向同一目录必须被目录锁拒绝，实际：%v", err)
	}

	// 3. 与此同时，workspace 44 指向不同目录 distinctDir → 允许并发持有并完成 sync.batch 应用
	raw44 := packageForWorkspace(t, "44", 44, 1, "hello.txt", "distinct ok")
	env44 := dirlockSingleFrameEnvelope(t, "44", 1, raw44)
	done44 := make(chan error, 1)
	go func() {
		done44 <- client.HandleMessage(context.Background(), "sync.batch", env44)
	}()

	select {
	case err := <-done44:
		if err != nil {
			client.releaseTarget("42", dirKey42)
			t.Fatalf("不同目录的 workspace 44 应能与 workspace 42 并发同步，实际失败：%v", err)
		}
	case <-time.After(5 * time.Second):
		client.releaseTarget("42", dirKey42)
		t.Fatal("不同目录的并发同步阻塞超时")
	}

	gotBytes, err := os.ReadFile(filepath.Join(distinctDir, "hello.txt"))
	if err != nil || string(gotBytes) != "distinct ok" {
		client.releaseTarget("42", dirKey42)
		t.Fatalf("distinctDir 文件未成功落盘：bytes=%q err=%v", gotBytes, err)
	}

	// 4. 释放 workspace 42 后，workspace 43 才允许继续写盘完成（串行语义成立）
	client.releaseTarget("42", dirKey42)
	raw43 := packageForWorkspace(t, "43", 43, 1, "shared.txt", "shared after release")
	env43 := dirlockSingleFrameEnvelope(t, "43", 1, raw43)
	if err := client.HandleMessage(context.Background(), "sync.batch", env43); err != nil {
		t.Fatalf("释放目录锁后 workspace 43 应当顺利完成同步，实际：%v", err)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	errs := make(chan error, 2)
	raw42b := packageForWorkspace(t, "42", 42, 2, "a.txt", "a")
	raw44b := packageForWorkspace(t, "44", 44, 2, "b.txt", "b")
	go func() {
		defer wg.Done()
		errs <- client.HandleMessage(context.Background(), "sync.batch", dirlockSingleFrameEnvelope(t, "42", 2, raw42b))
	}()
	go func() {
		defer wg.Done()
		errs <- client.HandleMessage(context.Background(), "sync.batch", dirlockSingleFrameEnvelope(t, "44", 2, raw44b))
	}()
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatalf("两目录真正并发执行 sync.batch 失败：%v", e)
		}
	}
}
