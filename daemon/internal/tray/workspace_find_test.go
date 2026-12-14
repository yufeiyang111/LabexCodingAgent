package tray

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
)

func startFindTestUIServer(t *testing.T, stateDir string, workspaceDir string) (*UIServer, *http.Cookie, int) {
	t.Helper()
	t.Setenv("LABEX_AGENT_STATE_DIR", stateDir)
	cfgPath := filepath.Join(stateDir, "config.json")
	cfg := device.Config{
		LocalFolders: []device.LocalFolder{
			{ID: -1, Name: "demo", Path: workspaceDir, LastOpenedAt: 100},
		},
	}
	if err := device.SaveConfig(cfgPath, cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	sessions := NewUISessionManager(UISessionConfig{BootstrapTTL: 30 * time.Second, SessionTTL: time.Hour})
	grant, err := sessions.IssueBootstrap("host-find", CapabilityWorkspaceRead)
	if err != nil {
		t.Fatalf("IssueBootstrap: %v", err)
	}
	hub := NewStateHub(AuthoritativeSources{
		StateDir:   stateDir,
		ConfigPath: cfgPath,
	})
	srv, err := StartUIServerWithOptions(hub, UIServerOptions{Sessions: sessions})
	if err != nil {
		t.Fatalf("StartUIServerWithOptions: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})
	origin := strings.TrimSuffix(srv.URL(), "/")
	cookie := exchangeSessionViaHTTP(t, srv.URL(), origin, grant.BootstrapToken)
	return srv, cookie, -1
}

func doFindGet(t *testing.T, baseURL string, params url.Values, cookie *http.Cookie) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, baseURL+"api/workspace/find?"+params.Encode(), nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("Do GET: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	return resp, string(body)
}

func TestWorkspaceFindContentNameIncludeAndLimits(t *testing.T) {
	stateDir := t.TempDir()
	root := t.TempDir()
	writeFixtureFile(t, root, "main.go", []byte("package main\n// FindMe marker\nfunc FindMe() {}\n"))
	writeFixtureFile(t, root, "sub/helper.go", []byte("package sub\nconst label = \"findme lower\"\n"))
	writeFixtureFile(t, root, "sub/notes.txt", []byte("FindMe in notes\n"))
	writeFixtureFile(t, root, "node_modules/pkg/index.js", []byte("FindMe in ignored node_modules\n"))
	writeFixtureFile(t, root, ".git/HEAD", []byte("FindMe in ignored git\n"))
	writeFixtureFile(t, root, "bin.dat", []byte{'a', 'b', 0, 'F', 'i', 'n', 'd', 'M', 'e'})
	longLine := strings.Repeat("x", 240) + "FindMeLongTail" + strings.Repeat("y", 40)
	writeFixtureFile(t, root, "long.txt", []byte(longLine+"\n"))

	srv, cookie, projectID := startFindTestUIServer(t, stateDir, root)

	// 1. content 不区分大小写 + include 过滤 + 跳过忽略目录与二进制文件。
	q := url.Values{}
	q.Set("projectId", strconv.Itoa(projectID))
	q.Set("mode", "content")
	q.Set("q", "FindMe")
	q.Set("include", "*.go")
	resp, body := doFindGet(t, srv.URL(), q, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("content find 必须 200：%d %s", resp.StatusCode, body)
	}
	var res WorkspaceFindResult
	if err := json.Unmarshal([]byte(body), &res); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(res.Matches) != 3 {
		t.Fatalf("*.go 应当命中 3 行，实际 %d: %+v", len(res.Matches), res.Matches)
	}
	for _, m := range res.Matches {
		if !strings.HasSuffix(m.Path, ".go") {
			t.Fatalf("include *.go 不得返回 %s", m.Path)
		}
		if strings.Contains(m.Path, "node_modules") || strings.Contains(m.Path, ".git") {
			t.Fatalf("必须跳过忽略目录：%s", m.Path)
		}
	}

	// 2. caseSensitive=true 只匹配精确大小写。
	q.Set("caseSensitive", "true")
	resp, body = doFindGet(t, srv.URL(), q, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("caseSensitive find 必须 200：%d %s", resp.StatusCode, body)
	}
	if err := json.Unmarshal([]byte(body), &res); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(res.Matches) != 2 {
		t.Fatalf("区分大小写 *.go 应当命中 2 行，实际 %d: %+v", len(res.Matches), res.Matches)
	}

	// 3. 长行截断与二进制跳过验证。
	qAll := url.Values{}
	qAll.Set("projectId", strconv.Itoa(projectID))
	qAll.Set("mode", "content")
	qAll.Set("q", "FindMe")
	resp, body = doFindGet(t, srv.URL(), qAll, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("all content find 必须 200：%d %s", resp.StatusCode, body)
	}
	if err := json.Unmarshal([]byte(body), &res); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	var sawLong bool
	for _, m := range res.Matches {
		if m.Path == "bin.dat" {
			t.Fatalf("二进制文件不得出现命中结果")
		}
		if m.Path == "long.txt" {
			sawLong = true
			if !strings.Contains(m.Text, "FindMeLongTail") {
				t.Fatalf("长行截断必须保留命中片段，实际 %q", m.Text)
			}
			if len([]rune(m.Text)) > workspaceFindLineMaxRunes+4 {
				t.Fatalf("长行输出超过截断上限：%d", len([]rune(m.Text)))
			}
		}
	}
	if !sawLong {
		t.Fatalf("应当命中 long.txt")
	}

	// 4. 分页与 truncated: true 显式标记。
	qAll.Set("limit", "2")
	qAll.Set("offset", "0")
	resp, body = doFindGet(t, srv.URL(), qAll, cookie)
	if err := json.Unmarshal([]byte(body), &res); err != nil {
		t.Fatalf("unmarshal page1: %v", err)
	}
	if len(res.Matches) != 2 || !res.Truncated || res.NextOffset != 2 {
		t.Fatalf("分页超限时必须设 truncated=true：%+v", res)
	}

	// 5. mode=name 文件名搜索。
	qName := url.Values{}
	qName.Set("projectId", strconv.Itoa(projectID))
	qName.Set("mode", "name")
	qName.Set("q", "helper")
	resp, body = doFindGet(t, srv.URL(), qName, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("name find 必须 200：%d %s", resp.StatusCode, body)
	}
	if err := json.Unmarshal([]byte(body), &res); err != nil {
		t.Fatalf("unmarshal name: %v", err)
	}
	if len(res.Matches) != 1 || res.Matches[0].Path != "sub/helper.go" {
		t.Fatalf("mode=name 应命中 sub/helper.go，实际 %+v", res.Matches)
	}
}

func TestWorkspaceFindAuthValidationAndSymlinkSafety(t *testing.T) {
	stateDir := t.TempDir()
	root := t.TempDir()
	outside := t.TempDir()
	writeFixtureFile(t, root, "inside.txt", []byte("secret-token\n"))
	writeFixtureFile(t, outside, "escape.txt", []byte("secret-token-outside\n"))

	if err := os.Symlink(filepath.Join(outside, "escape.txt"), filepath.Join(root, "link.txt")); err != nil && runtime.GOOS != "windows" {
		t.Fatalf("symlink: %v", err)
	}

	srv, cookie, projectID := startFindTestUIServer(t, stateDir, root)

	// 无 cookie -> 401。
	q := url.Values{}
	q.Set("projectId", strconv.Itoa(projectID))
	q.Set("q", "secret")
	resp, _ := doFindGet(t, srv.URL(), q, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("匿名请求必须 401，实际 %d", resp.StatusCode)
	}

	// 无 CapabilityWorkspaceRead 权限 -> 403。
	noReadGrant, err := srv.Sessions().IssueBootstrap("host-noread", CapabilitySettings)
	if err != nil {
		t.Fatalf("IssueBootstrap: %v", err)
	}
	noReadCookie := exchangeSessionViaHTTP(t, srv.URL(), strings.TrimSuffix(srv.URL(), "/"), noReadGrant.BootstrapToken)
	resp, body := doFindGet(t, srv.URL(), q, noReadCookie)
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "insufficient_capability") {
		t.Fatalf("缺少 workspace-read 必须 403，实际 %d %s", resp.StatusCode, body)
	}

	// 空 q 与非法 mode/include -> 400 invalid_request。
	badQ := url.Values{}
	badQ.Set("projectId", strconv.Itoa(projectID))
	badQ.Set("q", "   ")
	resp, body = doFindGet(t, srv.URL(), badQ, cookie)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "invalid_request") {
		t.Fatalf("空 q 必须 400 invalid_request，实际 %d %s", resp.StatusCode, body)
	}

	badMode := url.Values{}
	badMode.Set("projectId", strconv.Itoa(projectID))
	badMode.Set("q", "a")
	badMode.Set("mode", "regex")
	resp, body = doFindGet(t, srv.URL(), badMode, cookie)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "invalid_request") {
		t.Fatalf("非法 mode 必须 400，实际 %d %s", resp.StatusCode, body)
	}

	badInc := url.Values{}
	badInc.Set("projectId", strconv.Itoa(projectID))
	badInc.Set("q", "a")
	badInc.Set("include", "[")
	resp, body = doFindGet(t, srv.URL(), badInc, cookie)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "invalid_request") {
		t.Fatalf("非法 include 必须 400，实际 %d %s", resp.StatusCode, body)
	}

	// 符号链接不得泄露工作区外部文件内容。
	resp, body = doFindGet(t, srv.URL(), q, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("find 必须 200：%d %s", resp.StatusCode, body)
	}
	if strings.Contains(body, "escape") || strings.Contains(body, "outside") || strings.Contains(body, "link.txt") {
		t.Fatalf("不得通过 symlink 搜索工作区外文件：%s", body)
	}
}
