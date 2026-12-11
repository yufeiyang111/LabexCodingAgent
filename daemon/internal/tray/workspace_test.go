package tray

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

type workspaceFixture struct {
	root   string
	srv    *UIServer
	origin string
}

func newWorkspaceFixture(t *testing.T) *workspaceFixture {
	t.Helper()
	root := t.TempDir()
	hub := NewStateHub(AuthoritativeSources{
		DaemonVersion: "v-test",
		ReadBindings: func() ([]BindingStatus, error) {
			return []BindingStatus{{ProjectID: 42, LocalPath: root, Cursor: 7}}, nil
		},
	})
	hub.RefreshFromSources()

	srv, err := StartUIServerWithOptions(hub, UIServerOptions{
		Sessions: NewUISessionManager(UISessionConfig{BootstrapTTL: 30 * time.Second, SessionTTL: time.Hour}),
	})
	if err != nil {
		t.Fatalf("StartUIServerWithOptions: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})
	return &workspaceFixture{root: root, srv: srv, origin: strings.TrimSuffix(srv.URL(), "/")}
}

func (f *workspaceFixture) session(t *testing.T, caps ...SessionCapability) *http.Cookie {
	t.Helper()
	grant, err := f.srv.Sessions().IssueBootstrap("", caps...)
	if err != nil {
		t.Fatalf("IssueBootstrap: %v", err)
	}
	return exchangeSessionViaHTTP(t, f.srv.URL(), f.origin, grant.BootstrapToken)
}

func (f *workspaceFixture) readCookie(t *testing.T) *http.Cookie {
	t.Helper()
	return f.session(t, CapabilityWorkspaceRead)
}

func (f *workspaceFixture) writeCookie(t *testing.T) *http.Cookie {
	t.Helper()
	return f.session(t, CapabilityWorkspaceRead, CapabilityWorkspaceWrite)
}

func (f *workspaceFixture) treeURL(projectID int, path string, offset, limit int) string {
	query := url.Values{}
	query.Set("projectId", strconv.Itoa(projectID))
	query.Set("path", path)
	query.Set("offset", strconv.Itoa(offset))
	query.Set("limit", strconv.Itoa(limit))
	return f.srv.URL() + "api/workspace/tree?" + query.Encode()
}

func (f *workspaceFixture) fileURL(projectID int, path string, mtime string) string {
	query := url.Values{}
	query.Set("projectId", strconv.Itoa(projectID))
	query.Set("path", path)
	if mtime != "" {
		query.Set("mtime", mtime)
	}
	return f.srv.URL() + "api/workspace/file?" + query.Encode()
}

func writeFixtureFile(t *testing.T, root, rel string, content []byte) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("MkdirAll %s: %v", rel, err)
	}
	if err := os.WriteFile(full, content, 0o644); err != nil {
		t.Fatalf("WriteFile %s: %v", rel, err)
	}
}

func TestWorkspaceTreeListsRootSortedFilteredAndPaged(t *testing.T) {
	f := newWorkspaceFixture(t)
	writeFixtureFile(t, f.root, "src/main.go", []byte("package main\n"))
	writeFixtureFile(t, f.root, "node_modules/pkg/index.js", []byte("x"))
	writeFixtureFile(t, f.root, ".git/config", []byte("x"))
	writeFixtureFile(t, f.root, "target/out.class", []byte("x"))
	writeFixtureFile(t, f.root, ".gitignore", []byte("dist\n"))
	writeFixtureFile(t, f.root, "README.md", []byte("# demo\n"))
	writeFixtureFile(t, f.root, "B.txt", []byte("b"))
	writeFixtureFile(t, f.root, "a.txt", []byte("a"))

	cookie := f.readCookie(t)
	resp, body := doJSONGet(t, f.treeURL(42, "", 0, 200), f.origin, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("tree 必须 200：%d %s", resp.StatusCode, body)
	}
	var tree WorkspaceTree
	if err := json.Unmarshal([]byte(body), &tree); err != nil {
		t.Fatalf("decode tree: %v", err)
	}

	var names []string
	for _, entry := range tree.Entries {
		names = append(names, entry.Name)
		if entry.MTime <= 0 {
			t.Fatalf("条目必须带 mtime：%+v", entry)
		}
	}
	want := []string{"src", ".gitignore", "a.txt", "B.txt", "README.md"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("排序或过滤不对：%v（期望 %v）", names, want)
	}
	if tree.Entries[0].Path != "src" || !tree.Entries[0].IsDir {
		t.Fatalf("目录条目必须带相对路径与 isDir：%+v", tree.Entries[0])
	}
	if tree.HasMore || tree.NextOffset != len(tree.Entries) {
		t.Fatalf("单页放得下时不得报 hasMore：%+v", tree)
	}

	// 分页：limit+1 探测 hasMore，nextOffset 指向下一页。
	resp, body = doJSONGet(t, f.treeURL(42, "", 0, 2), f.origin, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("分页 tree 必须 200：%d %s", resp.StatusCode, body)
	}
	var firstPage WorkspaceTree
	if err := json.Unmarshal([]byte(body), &firstPage); err != nil {
		t.Fatalf("decode page: %v", err)
	}
	if len(firstPage.Entries) != 2 || !firstPage.HasMore || firstPage.NextOffset != 2 {
		t.Fatalf("首页分页不对：%+v", firstPage)
	}
	resp, body = doJSONGet(t, f.treeURL(42, "", 2, 2), f.origin, cookie)
	var secondPage WorkspaceTree
	if err := json.Unmarshal([]byte(body), &secondPage); err != nil {
		t.Fatalf("decode page 2: %v", err)
	}
	if len(secondPage.Entries) != 2 || !secondPage.HasMore || secondPage.NextOffset != 4 {
		t.Fatalf("第二页分页不对：%+v", secondPage)
	}
	resp, body = doJSONGet(t, f.treeURL(42, "", 4, 2), f.origin, cookie)
	var lastPage WorkspaceTree
	if err := json.Unmarshal([]byte(body), &lastPage); err != nil {
		t.Fatalf("decode page 3: %v", err)
	}
	if len(lastPage.Entries) != 1 || lastPage.HasMore || lastPage.Entries[0].Name != "README.md" {
		t.Fatalf("末页分页不对：%+v", lastPage)
	}
}

func TestWorkspaceTreeListsSubdirectoryAndRejectsUnsafePaths(t *testing.T) {
	f := newWorkspaceFixture(t)
	writeFixtureFile(t, f.root, "src/core/main.go", []byte("package main\n"))
	writeFixtureFile(t, f.root, "src/index.ts", []byte("export {}\n"))
	cookie := f.readCookie(t)

	resp, body := doJSONGet(t, f.treeURL(42, "src", 0, 200), f.origin, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("子目录 tree 必须 200：%d %s", resp.StatusCode, body)
	}
	var tree WorkspaceTree
	if err := json.Unmarshal([]byte(body), &tree); err != nil {
		t.Fatalf("decode tree: %v", err)
	}
	if len(tree.Entries) != 2 || tree.Entries[0].Name != "core" || tree.Entries[1].Path != "src/index.ts" {
		t.Fatalf("子目录条目不对：%+v", tree.Entries)
	}

	for _, unsafe := range []string{"..", "../..", `C:\Windows`, "/etc", "src/../../x", `\\server\share`} {
		resp, body = doJSONGet(t, f.treeURL(42, unsafe, 0, 200), f.origin, cookie)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "unsafe_path") {
			t.Fatalf("非法路径 %q 必须 400 unsafe_path：%d %s", unsafe, resp.StatusCode, body)
		}
	}

	resp, body = doJSONGet(t, f.treeURL(999, "", 0, 200), f.origin, cookie)
	if resp.StatusCode != http.StatusNotFound || !strings.Contains(body, "workspace_not_bound") {
		t.Fatalf("未绑定 projectId 必须 404 workspace_not_bound：%d %s", resp.StatusCode, body)
	}

	// 文件不是目录：不能当树列。
	resp, body = doJSONGet(t, f.treeURL(42, "src/index.ts", 0, 200), f.origin, cookie)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("对文件列树必须 400：%d %s", resp.StatusCode, body)
	}
}

func TestWorkspaceFileGetReturnsContentMtimeAndNotModified(t *testing.T) {
	f := newWorkspaceFixture(t)
	writeFixtureFile(t, f.root, "src/main.go", []byte("package main\n"))
	cookie := f.readCookie(t)

	resp, body := doJSONGet(t, f.fileURL(42, "src/main.go", ""), f.origin, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("file GET 必须 200：%d %s", resp.StatusCode, body)
	}
	var file WorkspaceFile
	if err := json.Unmarshal([]byte(body), &file); err != nil {
		t.Fatalf("decode file: %v", err)
	}
	if file.Content != "package main\n" || file.Path != "src/main.go" || file.Truncated || file.MTime <= 0 {
		t.Fatalf("文件响应不对：%+v", file)
	}

	// 客户端带 mtime 且与磁盘一致 → 304，不回内容。
	resp, body = doJSONGet(t, f.fileURL(42, "src/main.go", strconv.FormatInt(file.MTime, 10)), f.origin, cookie)
	if resp.StatusCode != http.StatusNotModified || body != "" {
		t.Fatalf("mtime 未变必须 304 且无正文：%d %q", resp.StatusCode, body)
	}

	// mtime 不同 → 正常返回。
	resp, _ = doJSONGet(t, f.fileURL(42, "src/main.go", strconv.FormatInt(file.MTime-1, 10)), f.origin, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("mtime 不同必须 200：%d", resp.StatusCode)
	}

	// 目录不是文件。
	resp, _ = doJSONGet(t, f.fileURL(42, "src", ""), f.origin, cookie)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("对目录读文件必须 400：%d", resp.StatusCode)
	}
}

func TestWorkspaceFileGetRejectsBinaryAndOversizeAndTruncatesPreview(t *testing.T) {
	f := newWorkspaceFixture(t)
	binary := make([]byte, 64)
	binary[10] = 0
	writeFixtureFile(t, f.root, "bin.dat", binary)
	writeFixtureFile(t, f.root, "huge.bin", make([]byte, workspaceHardMaxBytes+1))
	big := strings.Repeat("line\n", 600_000) // > 2 MB
	writeFixtureFile(t, f.root, "big.txt", []byte(big))
	// 非法 UTF-8 文本：按 UTF-8 解码成替换字符，不报错。
	writeFixtureFile(t, f.root, "latin.txt", []byte{'c', 'a', 'f', 0xE9, '\n'})
	cookie := f.readCookie(t)

	resp, body := doJSONGet(t, f.fileURL(42, "bin.dat", ""), f.origin, cookie)
	if resp.StatusCode != http.StatusUnsupportedMediaType || !strings.Contains(body, "binary_file") {
		t.Fatalf("二进制必须 415 binary_file：%d %s", resp.StatusCode, body)
	}
	if strings.Contains(body, "content") {
		t.Fatalf("二进制不得回内容：%s", body)
	}

	resp, body = doJSONGet(t, f.fileURL(42, "huge.bin", ""), f.origin, cookie)
	if resp.StatusCode != http.StatusRequestEntityTooLarge || !strings.Contains(body, "file_too_large") {
		t.Fatalf("超过硬上限必须 413 file_too_large：%d %s", resp.StatusCode, body)
	}

	resp, body = doJSONGet(t, f.fileURL(42, "big.txt", ""), f.origin, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("超大文本必须可预览：%d %s", resp.StatusCode, body)
	}
	var file WorkspaceFile
	if err := json.Unmarshal([]byte(body), &file); err != nil {
		t.Fatalf("decode big: %v", err)
	}
	if !file.Truncated || strings.Count(file.Content, "\n") != workspacePreviewMaxLines {
		t.Fatalf("超过预览上限必须截断到 %d 行：truncated=%v lines=%d",
			workspacePreviewMaxLines, file.Truncated, strings.Count(file.Content, "\n"))
	}

	resp, body = doJSONGet(t, f.fileURL(42, "latin.txt", ""), f.origin, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("非 UTF-8 文本不得报错：%d %s", resp.StatusCode, body)
	}
	var latin WorkspaceFile
	if err := json.Unmarshal([]byte(body), &latin); err != nil {
		t.Fatalf("decode latin: %v", err)
	}
	if !strings.Contains(latin.Content, "\ufffd") {
		t.Fatalf("非法序列必须解码成替换字符：%q", latin.Content)
	}
}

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
	oversize := strings.Repeat("a", workspaceWriteMaxBytes+1)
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
