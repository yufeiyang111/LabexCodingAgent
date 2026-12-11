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
	return newWorkspaceFixtureWithSources(t, root, AuthoritativeSources{
		DaemonVersion: "v-test",
		ReadBindings: func() ([]BindingStatus, error) {
			return []BindingStatus{{ProjectID: 42, LocalPath: root, Cursor: 7}}, nil
		},
	})
}

// newWorkspaceFixtureWithSources 用调用方给的根目录与权威来源起一个工作台夹具；
// 需要真实 config.json 的用例（workspace_roots_test.go）走这一条。
func newWorkspaceFixtureWithSources(t *testing.T, root string, sources AuthoritativeSources) *workspaceFixture {
	t.Helper()
	hub := NewStateHub(sources)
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
	if file.Content != "package main\n" || file.Path != "src/main.go" || file.MTime <= 0 {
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

func TestWorkspaceFileGetReturnsWholeFileAndRejectsBinaryAndOversize(t *testing.T) {
	f := newWorkspaceFixture(t)
	binary := make([]byte, 64)
	binary[10] = 0
	writeFixtureFile(t, f.root, "bin.dat", binary)
	writeFixtureFile(t, f.root, "huge.bin", make([]byte, workspaceMaxFileBytes+1))
	// 3 MB 文本：远超旧预览上限，必须整份返回，不能只给前若干行。
	big := strings.Repeat("line\n", 600_000)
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
		t.Fatalf("超过单文件上限必须 413 file_too_large：%d %s", resp.StatusCode, body)
	}

	resp, body = doJSONGet(t, f.fileURL(42, "big.txt", ""), f.origin, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("大文本必须可打开：%d %s", resp.StatusCode, body)
	}
	var file WorkspaceFile
	if err := json.Unmarshal([]byte(body), &file); err != nil {
		t.Fatalf("decode big: %v", err)
	}
	// 全量：字节与行数都与磁盘一致，没有截断。
	if file.Content != big {
		t.Fatalf("必须返回全部内容：期望 %d 字节，实际 %d 字节",
			len(big), len(file.Content))
	}
	if file.Size != int64(len(big)) {
		t.Fatalf("size 必须是磁盘真实大小：%d，期望 %d", file.Size, len(big))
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
