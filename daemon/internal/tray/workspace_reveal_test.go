package tray

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

// fakeRevealLauncher 记录被要求打开的目录，绝不真的弹 explorer.exe。
type fakeRevealLauncher struct {
	opened []string
	err    error
}

func (f *fakeRevealLauncher) OpenURL(string) error { return nil }

func (f *fakeRevealLauncher) OpenDirectory(dirPath string) error {
	if f.err != nil {
		return f.err
	}
	f.opened = append(f.opened, dirPath)
	return nil
}

// withFakeRevealLauncher 在本用例期间替换包级启动器，结束后还原。
func withFakeRevealLauncher(t *testing.T) *fakeRevealLauncher {
	t.Helper()
	fake := &fakeRevealLauncher{}
	prev := workspaceRevealLauncher
	workspaceRevealLauncher = fake
	t.Cleanup(func() { workspaceRevealLauncher = prev })
	return fake
}

func revealPost(t *testing.T, f *workspaceFixture, body string, cookie *http.Cookie, origin string) (*http.Response, string) {
	t.Helper()
	return doJSONPost(t, f.srv.URL()+"api/workspace/reveal", "", origin, "application/json", body, cookie)
}

func TestWorkspaceRevealRejectsUnauthorizedAndMissingOrigin(t *testing.T) {
	f := newWorkspaceFixture(t)
	writeFixtureFile(t, f.root, "src/main.go", []byte("package main\n"))
	fake := withFakeRevealLauncher(t)
	body := `{"projectId":42,"path":"src"}`

	// 匿名 → 401。
	resp, _ := revealPost(t, f, body, nil, f.origin)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("匿名必须 401：%d", resp.StatusCode)
	}

	// 缺 Origin → 403 forbidden_origin。
	resp, respBody := revealPost(t, f, body, f.readCookie(t), "")
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(respBody, "forbidden_origin") {
		t.Fatalf("缺 Origin 必须 403 forbidden_origin：%d %s", resp.StatusCode, respBody)
	}

	// 只读会话够用：reveal 只要 CapabilityWorkspaceRead，不是写操作。
	resp, respBody = revealPost(t, f, body, f.readCookie(t), f.origin)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("只读会话必须 200：%d %s", resp.StatusCode, respBody)
	}
	if len(fake.opened) != 1 {
		t.Fatalf("被拒请求不得打开资源管理器：%v", fake.opened)
	}
}

func TestWorkspaceRevealMissingPathIsNotFound(t *testing.T) {
	f := newWorkspaceFixture(t)
	fake := withFakeRevealLauncher(t)
	cookie := f.readCookie(t)

	resp, body := revealPost(t, f, `{"projectId":42,"path":"src/nope"}`, cookie, f.origin)
	if resp.StatusCode != http.StatusNotFound || !strings.Contains(body, "not_found") {
		t.Fatalf("不存在的路径必须 404 not_found：%d %s", resp.StatusCode, body)
	}
	if len(fake.opened) != 0 {
		t.Fatalf("404 不得静默打开父目录：%v", fake.opened)
	}
}

func TestWorkspaceRevealOpensDirectoryOrParentOfFile(t *testing.T) {
	f := newWorkspaceFixture(t)
	writeFixtureFile(t, f.root, "src/main.go", []byte("package main\n"))
	fake := withFakeRevealLauncher(t)
	cookie := f.readCookie(t)

	// 目录：打开它自己。
	resp, body := revealPost(t, f, `{"projectId":42,"path":"src"}`, cookie, f.origin)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("目录必须 200：%d %s", resp.StatusCode, body)
	}
	if len(fake.opened) != 1 || fake.opened[0] != filepath.Join(f.root, "src") {
		t.Fatalf("必须打开 src 目录：%v", fake.opened)
	}

	// 文件：打开它所在的目录。
	resp, body = revealPost(t, f, `{"projectId":42,"path":"src/main.go"}`, cookie, f.origin)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("文件必须 200：%d %s", resp.StatusCode, body)
	}
	if len(fake.opened) != 2 || fake.opened[1] != filepath.Join(f.root, "src") {
		t.Fatalf("文件必须打开父目录：%v", fake.opened)
	}

	// 空路径 = 工作区根。
	resp, body = revealPost(t, f, `{"projectId":42,"path":""}`, cookie, f.origin)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("根目录必须 200：%d %s", resp.StatusCode, body)
	}
	if len(fake.opened) != 3 || fake.opened[2] != filepath.Clean(f.root) {
		t.Fatalf("空路径必须打开工作区根：%v", fake.opened)
	}
}

func TestWorkspaceRevealRejectsUnsafePath(t *testing.T) {
	f := newWorkspaceFixture(t)
	fake := withFakeRevealLauncher(t)
	cookie := f.readCookie(t)

	for _, unsafe := range unsafeWorkspacePaths() {
		payload, _ := json.Marshal(WorkspaceRevealRequest{ProjectID: 42, Path: unsafe})
		resp, body := revealPost(t, f, string(payload), cookie, f.origin)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "unsafe_path") {
			t.Fatalf("非法路径 %q 必须 400 unsafe_path：%d %s", unsafe, resp.StatusCode, body)
		}
	}
	if len(fake.opened) != 0 {
		t.Fatalf("被拒请求不得打开资源管理器：%v", fake.opened)
	}
}
