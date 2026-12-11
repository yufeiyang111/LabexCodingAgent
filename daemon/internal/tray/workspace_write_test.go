package tray

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkspaceFileWriteSavesAtomicallyAndEnforcesLimits(t *testing.T) {
	f := newWorkspaceFixture(t)
	cookie := f.writeCookie(t)

	payload, _ := json.Marshal(WorkspaceWriteRequest{ProjectID: 42, Path: "src/new.txt", Content: "hello\n"})
	resp, body := doJSONPost(t, f.srv.URL()+"api/workspace/file", "", f.origin, "application/json", string(payload), cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("写入必须 200：%d %s", resp.StatusCode, body)
	}
	saved, err := os.ReadFile(filepath.Join(f.root, "src", "new.txt"))
	if err != nil || string(saved) != "hello\n" {
		t.Fatalf("磁盘内容不对：%q %v", saved, err)
	}
	var written WorkspaceFile
	if err := json.Unmarshal([]byte(body), &written); err != nil {
		t.Fatalf("decode write: %v", err)
	}
	if written.MTime <= 0 || written.Size != int64(len("hello\n")) {
		t.Fatalf("写入响应必须带新的 mtime 与大小：%+v", written)
	}

	// 直接覆盖，不做冲突检测。
	payload, _ = json.Marshal(WorkspaceWriteRequest{ProjectID: 42, Path: "src/new.txt", Content: "second\n"})
	resp, body = doJSONPost(t, f.srv.URL()+"api/workspace/file", "", f.origin, "application/json", string(payload), cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("覆盖写入必须 200：%d %s", resp.StatusCode, body)
	}
	saved, _ = os.ReadFile(filepath.Join(f.root, "src", "new.txt"))
	if string(saved) != "second\n" {
		t.Fatalf("必须直接覆盖：%q", saved)
	}

	for _, unsafe := range []string{"../escape.txt", `C:\escape.txt`, "/etc/passwd", ".ssh/authorized_keys"} {
		payload, _ = json.Marshal(WorkspaceWriteRequest{ProjectID: 42, Path: unsafe, Content: "x"})
		resp, body = doJSONPost(t, f.srv.URL()+"api/workspace/file", "", f.origin, "application/json", string(payload), cookie)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "unsafe_path") {
			t.Fatalf("非法写入路径 %q 必须 400 unsafe_path：%d %s", unsafe, resp.StatusCode, body)
		}
	}

	payload, _ = json.Marshal(WorkspaceWriteRequest{ProjectID: 999, Path: "a.txt", Content: "x"})
	resp, body = doJSONPost(t, f.srv.URL()+"api/workspace/file", "", f.origin, "application/json", string(payload), cookie)
	if resp.StatusCode != http.StatusNotFound || !strings.Contains(body, "workspace_not_bound") {
		t.Fatalf("未绑定 projectId 必须 404：%d %s", resp.StatusCode, body)
	}

	// 超过写入上限 → 413 file_too_large，且磁盘不变。
	oversize := strings.Repeat("a", workspaceMaxFileBytes+1)
	payload, _ = json.Marshal(WorkspaceWriteRequest{ProjectID: 42, Path: "src/new.txt", Content: oversize})
	resp, body = doJSONPost(t, f.srv.URL()+"api/workspace/file", "", f.origin, "application/json", string(payload), cookie)
	if resp.StatusCode != http.StatusRequestEntityTooLarge || !strings.Contains(body, "file_too_large") {
		t.Fatalf("超过写入上限必须 413：%d %s", resp.StatusCode, body)
	}
	saved, _ = os.ReadFile(filepath.Join(f.root, "src", "new.txt"))
	if string(saved) != "second\n" {
		t.Fatalf("超限写入不得改动磁盘：%q", saved)
	}
}

// TestWorkspaceLargeFileRoundTripsWholeContent 验证大文件「打开 → 原样存回」不丢内容。
//
// 这是取消预览截断后的核心契约：能打开的文件必须能完整存回去。
// 3 MB 文本远超旧预览上限（2 MB / 2000 行），若还有截断，这里会立刻失败。
func TestWorkspaceLargeFileRoundTripsWholeContent(t *testing.T) {
	f := newWorkspaceFixture(t)
	// 3 MB，行数远超 2000，且尾部有可辨识的哨兵。
	body := strings.Repeat("line\n", 600_000) + "SENTINEL-TAIL\n"
	writeFixtureFile(t, f.root, "big.txt", []byte(body))
	cookie := f.writeCookie(t)

	resp, raw := doJSONGet(t, f.fileURL(42, "big.txt", ""), f.origin, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("大文件必须能打开：%d %s", resp.StatusCode, raw)
	}
	var read WorkspaceFile
	if err := json.Unmarshal([]byte(raw), &read); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if read.Content != body {
		t.Fatalf("必须整份返回：期望 %d 字节，实际 %d 字节", len(body), len(read.Content))
	}
	if !strings.Contains(read.Content, "SENTINEL-TAIL") {
		t.Fatal("尾部内容必须存在，不能是前若干行")
	}

	// 原样写回（加一行），磁盘上必须完整。
	next := read.Content + "appended\n"
	payload, _ := json.Marshal(WorkspaceWriteRequest{ProjectID: 42, Path: "big.txt", Content: next})
	resp, raw = doJSONPost(t, f.srv.URL()+"api/workspace/file", "", f.origin, "application/json", string(payload), cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("大文件必须能存回：%d %s", resp.StatusCode, raw)
	}
	saved, err := os.ReadFile(filepath.Join(f.root, "big.txt"))
	if err != nil {
		t.Fatalf("读回磁盘失败：%v", err)
	}
	if string(saved) != next {
		t.Fatalf("存回后磁盘必须完整：期望 %d 字节，实际 %d 字节", len(next), len(saved))
	}
	if !strings.Contains(string(saved), "SENTINEL-TAIL") {
		t.Fatal("存回后尾部哨兵必须还在")
	}
}

func TestWorkspaceEndpointsEnforceCapabilitiesAndSession(t *testing.T) {
	f := newWorkspaceFixture(t)
	writeFixtureFile(t, f.root, "a.txt", []byte("a"))

	// 只读会话不能写。
	readOnly := f.readCookie(t)
	payload, _ := json.Marshal(WorkspaceWriteRequest{ProjectID: 42, Path: "a.txt", Content: "x"})
	resp, body := doJSONPost(t, f.srv.URL()+"api/workspace/file", "", f.origin, "application/json", string(payload), readOnly)
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "insufficient_capability") {
		t.Fatalf("只读会话写入必须 403：%d %s", resp.StatusCode, body)
	}

	// 没有 workspace-read 的会话不能读。
	syncOnly := f.session(t, CapabilitySync)
	resp, body = doJSONGet(t, f.treeURL(42, "", 0, 200), f.origin, syncOnly)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("缺少 workspace-read 必须 403：%d %s", resp.StatusCode, body)
	}

	// 匿名必须 401。
	resp, _ = doJSONGet(t, f.treeURL(42, "", 0, 200), f.origin)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("匿名必须 401：%d", resp.StatusCode)
	}

	// 撤销后一律 401。
	cookie := f.writeCookie(t)
	f.srv.Sessions().RevokeAll()
	resp, _ = doJSONGet(t, f.treeURL(42, "", 0, 200), f.origin, cookie)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("撤销后 tree 必须 401：%d", resp.StatusCode)
	}
	resp, _ = doJSONPost(t, f.srv.URL()+"api/workspace/file", "", f.origin, "application/json", string(payload), cookie)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("撤销后写入必须 401：%d", resp.StatusCode)
	}
}

func TestWorkspaceEndpointsRejectNonGetAndMissingOrigin(t *testing.T) {
	f := newWorkspaceFixture(t)
	writeFixtureFile(t, f.root, "a.txt", []byte("a"))
	cookie := f.writeCookie(t)

	resp, _ := doJSONPost(t, f.treeURL(42, "", 0, 200), "", f.origin, "application/json", `{}`, cookie)
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("tree 只接受 GET：%d", resp.StatusCode)
	}

	payload, _ := json.Marshal(WorkspaceWriteRequest{ProjectID: 42, Path: "a.txt", Content: "x"})
	resp, body := doJSONPost(t, f.srv.URL()+"api/workspace/file", "", "", "application/json", string(payload), cookie)
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "forbidden_origin") {
		t.Fatalf("写入缺 Origin 必须 403：%d %s", resp.StatusCode, body)
	}
}
