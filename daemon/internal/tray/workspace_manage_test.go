package tray

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// unsafeWorkspacePaths 是必须被拒绝的路径穿越样本。
//
// `..\..\etc` 的段分隔符是反斜杠：Windows 下 filepath.Clean 会切出 `..` 段并被
// SafeRelPath 拒绝；Linux 下它只是一个含反斜杠的合法文件名，不会逃出绑定根，
// 所以只在 Windows 断言——跨平台样本用 `/` 分隔的那几条。
func unsafeWorkspacePaths() []string {
	paths := []string{"../etc", "src/../../etc", "/etc/passwd", `C:\escape`, ".ssh/authorized_keys"}
	if runtime.GOOS == "windows" {
		paths = append(paths, `..\..\etc`)
	}
	return paths
}

func TestWorkspaceCreateDoesNotOverwriteExistingFile(t *testing.T) {
	f := newWorkspaceFixture(t)
	writeFixtureFile(t, f.root, "src/new.txt", []byte("original\n"))
	cookie := f.writeCookie(t)
	endpoint := f.srv.URL() + "api/workspace/file"

	// Create=true 且目标已存在 → 409 file_exists，磁盘一个字都不能动。
	payload, _ := json.Marshal(WorkspaceWriteRequest{ProjectID: 42, Path: "src/new.txt", Content: "clobber\n", Create: true})
	resp, body := doJSONPost(t, endpoint, "", f.origin, "application/json", string(payload), cookie)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(body, "file_exists") {
		t.Fatalf("新建同名文件必须 409 file_exists：%d %s", resp.StatusCode, body)
	}
	saved, err := os.ReadFile(filepath.Join(f.root, "src", "new.txt"))
	if err != nil || string(saved) != "original\n" {
		t.Fatalf("409 不得改写磁盘：%q %v", saved, err)
	}

	// Create=true 且目标不存在 → 200 并落盘。
	payload, _ = json.Marshal(WorkspaceWriteRequest{ProjectID: 42, Path: "src/created.txt", Content: "fresh\n", Create: true})
	resp, body = doJSONPost(t, endpoint, "", f.origin, "application/json", string(payload), cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("新建文件必须 200：%d %s", resp.StatusCode, body)
	}
	saved, err = os.ReadFile(filepath.Join(f.root, "src", "created.txt"))
	if err != nil || string(saved) != "fresh\n" {
		t.Fatalf("新建内容不对：%q %v", saved, err)
	}

	// Create=false（保存）仍然直接覆盖：既有写入语义不变。
	payload, _ = json.Marshal(WorkspaceWriteRequest{ProjectID: 42, Path: "src/new.txt", Content: "saved\n"})
	resp, _ = doJSONPost(t, endpoint, "", f.origin, "application/json", string(payload), cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("保存必须仍然覆盖：%d", resp.StatusCode)
	}
	saved, _ = os.ReadFile(filepath.Join(f.root, "src", "new.txt"))
	if string(saved) != "saved\n" {
		t.Fatalf("保存必须覆盖磁盘：%q", saved)
	}

	// Create=true 也要过路径安全。
	for _, unsafe := range unsafeWorkspacePaths() {
		payload, _ = json.Marshal(WorkspaceWriteRequest{ProjectID: 42, Path: unsafe, Content: "x", Create: true})
		resp, body = doJSONPost(t, endpoint, "", f.origin, "application/json", string(payload), cookie)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "unsafe_path") {
			t.Fatalf("非法新建路径 %q 必须 400 unsafe_path：%d %s", unsafe, resp.StatusCode, body)
		}
	}
}

func TestWorkspaceMkdirCreatesDirectoryAndRejectsConflicts(t *testing.T) {
	f := newWorkspaceFixture(t)
	writeFixtureFile(t, f.root, "src/main.go", []byte("package main\n"))
	cookie := f.writeCookie(t)
	endpoint := f.srv.URL() + "api/workspace/mkdir"

	post := func(path string) (*http.Response, string) {
		payload, _ := json.Marshal(WorkspaceMkdirRequest{ProjectID: 42, Path: path})
		return doJSONPost(t, endpoint, "", f.origin, "application/json", string(payload), cookie)
	}

	resp, body := post("src/newdir")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("mkdir 必须 200：%d %s", resp.StatusCode, body)
	}
	info, err := os.Stat(filepath.Join(f.root, "src", "newdir"))
	if err != nil || !info.IsDir() {
		t.Fatalf("目录必须落盘：%v", err)
	}

	// 已存在 → 409 already_exists。
	resp, body = post("src/newdir")
	if resp.StatusCode != http.StatusConflict || !strings.Contains(body, "already_exists") {
		t.Fatalf("重复 mkdir 必须 409 already_exists：%d %s", resp.StatusCode, body)
	}

	// 路径上已有同名文件 → 同样 409，且不得把文件变成目录或改写它。
	resp, body = post("src/main.go")
	if resp.StatusCode != http.StatusConflict || !strings.Contains(body, "already_exists") {
		t.Fatalf("同名文件必须 409 already_exists：%d %s", resp.StatusCode, body)
	}
	saved, _ := os.ReadFile(filepath.Join(f.root, "src", "main.go"))
	if string(saved) != "package main\n" {
		t.Fatalf("mkdir 不得改写已有文件：%q", saved)
	}

	// 忽略列表里的目录名不拒绝：忽略列表只影响树的显示。
	resp, body = post("build")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("mkdir build 必须 200：%d %s", resp.StatusCode, body)
	}

	for _, unsafe := range unsafeWorkspacePaths() {
		resp, body = post(unsafe)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "unsafe_path") {
			t.Fatalf("非法 mkdir 路径 %q 必须 400 unsafe_path：%d %s", unsafe, resp.StatusCode, body)
		}
	}
}

func TestWorkspaceRenameMovesAndRejectsConflicts(t *testing.T) {
	f := newWorkspaceFixture(t)
	writeFixtureFile(t, f.root, "src/a.js", []byte("a\n"))
	writeFixtureFile(t, f.root, "src/b.js", []byte("b\n"))
	writeFixtureFile(t, f.root, "docs/readme.md", []byte("docs\n"))
	cookie := f.writeCookie(t)
	endpoint := f.srv.URL() + "api/workspace/rename"

	post := func(from, to string) (*http.Response, string) {
		payload, _ := json.Marshal(WorkspaceRenameRequest{ProjectID: 42, From: from, To: to})
		return doJSONPost(t, endpoint, "", f.origin, "application/json", string(payload), cookie)
	}

	resp, body := post("src/a.js", "src/a-renamed.js")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rename 必须 200：%d %s", resp.StatusCode, body)
	}
	moved, err := os.ReadFile(filepath.Join(f.root, "src", "a-renamed.js"))
	if err != nil || string(moved) != "a\n" {
		t.Fatalf("重命名后内容必须保留：%q %v", moved, err)
	}
	if _, statErr := os.Stat(filepath.Join(f.root, "src", "a.js")); !os.IsNotExist(statErr) {
		t.Fatalf("原路径必须消失：%v", statErr)
	}

	// 目标已存在 → 409 already_exists，不覆盖。
	resp, body = post("src/a-renamed.js", "src/b.js")
	if resp.StatusCode != http.StatusConflict || !strings.Contains(body, "already_exists") {
		t.Fatalf("目标已存在必须 409 already_exists：%d %s", resp.StatusCode, body)
	}
	kept, _ := os.ReadFile(filepath.Join(f.root, "src", "b.js"))
	if string(kept) != "b\n" {
		t.Fatalf("409 不得覆盖目标：%q", kept)
	}

	// 源不存在 → 404 not_found。
	resp, body = post("src/missing.js", "src/other.js")
	if resp.StatusCode != http.StatusNotFound || !strings.Contains(body, "not_found") {
		t.Fatalf("源不存在必须 404 not_found：%d %s", resp.StatusCode, body)
	}

	// 目录重命名：子文件跟着走。
	resp, body = post("docs", "docs2")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("目录重命名必须 200：%d %s", resp.StatusCode, body)
	}
	if _, statErr := os.Stat(filepath.Join(f.root, "docs2", "readme.md")); statErr != nil {
		t.Fatalf("子文件必须跟着走：%v", statErr)
	}

	// 两端都必须过路径安全，且被拒的请求不得动磁盘。
	for _, unsafe := range unsafeWorkspacePaths() {
		resp, body = post(unsafe, "src/out.js")
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "unsafe_path") {
			t.Fatalf("非法 from %q 必须 400 unsafe_path：%d %s", unsafe, resp.StatusCode, body)
		}
		resp, body = post("src/b.js", unsafe)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "unsafe_path") {
			t.Fatalf("非法 to %q 必须 400 unsafe_path：%d %s", unsafe, resp.StatusCode, body)
		}
	}
	kept, _ = os.ReadFile(filepath.Join(f.root, "src", "b.js"))
	if string(kept) != "b\n" {
		t.Fatalf("非法路径请求不得动磁盘：%q", kept)
	}
}

func TestWorkspaceDeleteRemovesFileAndEmptyDirOnly(t *testing.T) {
	f := newWorkspaceFixture(t)
	writeFixtureFile(t, f.root, "src/a.js", []byte("a\n"))
	writeFixtureFile(t, f.root, "full/child.txt", []byte("c\n"))
	if err := os.MkdirAll(filepath.Join(f.root, "empty"), 0o755); err != nil {
		t.Fatalf("MkdirAll empty: %v", err)
	}
	cookie := f.writeCookie(t)
	endpoint := f.srv.URL() + "api/workspace/delete"

	post := func(path string) (*http.Response, string) {
		payload, _ := json.Marshal(WorkspaceDeleteRequest{ProjectID: 42, Path: path})
		return doJSONPost(t, endpoint, "", f.origin, "application/json", string(payload), cookie)
	}

	// 文件：删掉。
	resp, body := post("src/a.js")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("删除文件必须 200：%d %s", resp.StatusCode, body)
	}
	if _, statErr := os.Stat(filepath.Join(f.root, "src", "a.js")); !os.IsNotExist(statErr) {
		t.Fatalf("文件必须消失：%v", statErr)
	}

	// 空目录：删掉。
	resp, body = post("empty")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("删除空目录必须 200：%d %s", resp.StatusCode, body)
	}
	if _, statErr := os.Stat(filepath.Join(f.root, "empty")); !os.IsNotExist(statErr) {
		t.Fatalf("空目录必须消失：%v", statErr)
	}

	// 非空目录：409 dir_not_empty，目录与内容都必须在。
	resp, body = post("full")
	if resp.StatusCode != http.StatusConflict || !strings.Contains(body, "dir_not_empty") {
		t.Fatalf("非空目录必须 409 dir_not_empty：%d %s", resp.StatusCode, body)
	}
	if _, statErr := os.Stat(filepath.Join(f.root, "full", "child.txt")); statErr != nil {
		t.Fatalf("非空目录内容不得被删：%v", statErr)
	}

	// 不存在 → 404 not_found。
	resp, body = post("src/missing.js")
	if resp.StatusCode != http.StatusNotFound || !strings.Contains(body, "not_found") {
		t.Fatalf("删除不存在的路径必须 404 not_found：%d %s", resp.StatusCode, body)
	}

	// 空路径与根目录必须被拒绝：删根等于删整个绑定目录。
	for _, bad := range []string{"", "."} {
		resp, body = post(bad)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "unsafe_path") {
			t.Fatalf("删除 %q 必须 400 unsafe_path：%d %s", bad, resp.StatusCode, body)
		}
	}

	for _, unsafe := range unsafeWorkspacePaths() {
		resp, body = post(unsafe)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "unsafe_path") {
			t.Fatalf("非法 delete 路径 %q 必须 400 unsafe_path：%d %s", unsafe, resp.StatusCode, body)
		}
	}
	if _, statErr := os.Stat(filepath.Join(f.root, "full", "child.txt")); statErr != nil {
		t.Fatalf("被拒请求不得动磁盘：%v", statErr)
	}
}

func TestWorkspaceManageEndpointsRequireCapabilityAndOrigin(t *testing.T) {
	f := newWorkspaceFixture(t)
	writeFixtureFile(t, f.root, "src/a.js", []byte("a\n"))
	readOnly := f.readCookie(t)
	write := f.writeCookie(t)

	calls := []struct {
		path string
		body string
	}{
		{"api/workspace/mkdir", `{"projectId":42,"path":"src/newdir"}`},
		{"api/workspace/rename", `{"projectId":42,"from":"src/a.js","to":"src/b.js"}`},
		{"api/workspace/delete", `{"projectId":42,"path":"src/a.js"}`},
	}

	for _, call := range calls {
		endpoint := f.srv.URL() + call.path

		// 只读会话必须 403 insufficient_capability。
		resp, body := doJSONPost(t, endpoint, "", f.origin, "application/json", call.body, readOnly)
		if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "insufficient_capability") {
			t.Fatalf("%s 只读会话必须 403：%d %s", call.path, resp.StatusCode, body)
		}

		// 缺 Origin 必须 403 forbidden_origin。
		resp, body = doJSONPost(t, endpoint, "", "", "application/json", call.body, write)
		if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "forbidden_origin") {
			t.Fatalf("%s 缺 Origin 必须 403：%d %s", call.path, resp.StatusCode, body)
		}

		// 匿名必须 401。
		resp, _ = doJSONPost(t, endpoint, "", f.origin, "application/json", call.body)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s 匿名必须 401：%d", call.path, resp.StatusCode)
		}
	}

	// 上面这些被拒的请求一条都不许动磁盘。
	if _, err := os.Stat(filepath.Join(f.root, "src", "a.js")); err != nil {
		t.Fatalf("被拒请求不得删除文件：%v", err)
	}
	if _, err := os.Stat(filepath.Join(f.root, "src", "newdir")); !os.IsNotExist(err) {
		t.Fatalf("被拒请求不得创建目录：%v", err)
	}
}
