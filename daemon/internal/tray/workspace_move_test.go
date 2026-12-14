package tray

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
)

func startMoveTestUIServer(t *testing.T, stateDir, root string) (*UIServer, string, *http.Cookie, *http.Cookie) {
	t.Helper()
	t.Setenv("LABEX_AGENT_STATE_DIR", stateDir)
	cfgPath := filepath.Join(stateDir, "config.json")
	if err := device.SaveConfig(cfgPath, device.Config{
		LocalFolders: []device.LocalFolder{{ID: -1, Name: "demo", Path: root}},
	}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	sessions := NewUISessionManager(UISessionConfig{BootstrapTTL: 30 * time.Second, SessionTTL: time.Hour})
	hub := NewStateHub(AuthoritativeSources{StateDir: stateDir, ConfigPath: cfgPath})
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
	roGrant, _ := sessions.IssueBootstrap("ro", CapabilityWorkspaceRead)
	rwGrant, _ := sessions.IssueBootstrap("rw", CapabilityWorkspaceRead, CapabilityWorkspaceWrite)
	return srv, origin, exchangeSessionViaHTTP(t, srv.URL(), origin, roGrant.BootstrapToken), exchangeSessionViaHTTP(t, srv.URL(), origin, rwGrant.BootstrapToken)
}

func TestWorkspaceMoveFilesDirsConflictsAndSafety(t *testing.T) {
	stateDir := t.TempDir()
	root := t.TempDir()
	writeFixtureFile(t, root, "src/a.js", []byte("a\n"))
	writeFixtureFile(t, root, "src/sub/b.js", []byte("b\n"))
	writeFixtureFile(t, root, "dest/a.js", []byte("existing\n"))
	if err := os.MkdirAll(filepath.Join(root, "empty"), 0o755); err != nil {
		t.Fatalf("MkdirAll empty: %v", err)
	}

	srv, origin, roCookie, rwCookie := startMoveTestUIServer(t, stateDir, root)
	endpoint := srv.URL() + "api/workspace/move"
	post := func(from, to string, cookie *http.Cookie, reqOrigin string) (*http.Response, string) {
		payload, _ := json.Marshal(WorkspaceMoveRequest{ProjectID: -1, From: from, To: to})
		return doJSONPost(t, endpoint, "", reqOrigin, "application/json", string(payload), cookie)
	}

	// 1. 权限与 Origin 边界。
	resp, body := post("src/a.js", "empty", roCookie, origin)
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "insufficient_capability") {
		t.Fatalf("只读会话 move 必须 403：%d %s", resp.StatusCode, body)
	}
	resp, body = post("src/a.js", "empty", rwCookie, "")
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "forbidden_origin") {
		t.Fatalf("缺 Origin move 必须 403：%d %s", resp.StatusCode, body)
	}

	// 2. 冲突返回 409 且绝不覆盖。
	resp, body = post("src/a.js", "dest", rwCookie, origin)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(body, "already_exists") {
		t.Fatalf("目标存在必须 409 already_exists：%d %s", resp.StatusCode, body)
	}
	kept, _ := os.ReadFile(filepath.Join(root, "dest", "a.js"))
	if string(kept) != "existing\n" {
		t.Fatalf("冲突不得覆盖目标：%q", kept)
	}

	// 3. 禁止把目录移动到自身或子目录下。
	resp, body = post("src", "src", rwCookie, origin)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "invalid_request") {
		t.Fatalf("移动到自身必须 400：%d %s", resp.StatusCode, body)
	}
	resp, body = post("src", "src/sub", rwCookie, origin)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "invalid_request") {
		t.Fatalf("移动到子目录必须 400：%d %s", resp.StatusCode, body)
	}

	// 4. 正常移动文件到子目录、再移动到根目录 (To="")。
	resp, body = post("src/a.js", "empty", rwCookie, origin)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"empty/a.js"`) {
		t.Fatalf("移动文件失败：%d %s", resp.StatusCode, body)
	}
	resp, body = post("empty/a.js", "", rwCookie, origin)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"a.js"`) {
		t.Fatalf("移动到根目录失败：%d %s", resp.StatusCode, body)
	}
	if _, err := os.Stat(filepath.Join(root, "a.js")); err != nil {
		t.Fatalf("根目录下文件应存在：%v", err)
	}

	// 5. 移动目录。
	resp, body = post("src/sub", "dest", rwCookie, origin)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"dest/sub"`) {
		t.Fatalf("移动目录失败：%d %s", resp.StatusCode, body)
	}
	if _, err := os.Stat(filepath.Join(root, "dest", "sub", "b.js")); err != nil {
		t.Fatalf("子目录文件应跟着走：%v", err)
	}

	// 6. 路径穿越与 symlink 拒绝。
	for _, bad := range unsafeWorkspacePaths() {
		resp, body = post(bad, "dest", rwCookie, origin)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "unsafe_path") {
			t.Fatalf("非法 from %q 必须 400 unsafe_path：%d %s", bad, resp.StatusCode, body)
		}
		resp, body = post("a.js", bad, rwCookie, origin)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "unsafe_path") {
			t.Fatalf("非法 to %q 必须 400 unsafe_path：%d %s", bad, resp.StatusCode, body)
		}
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "symdir")); err == nil || runtime.GOOS != "windows" {
		if err != nil {
			t.Fatalf("symlink: %v", err)
		}
		resp, body = post("a.js", "symdir", rwCookie, origin)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "unsafe_path") {
			t.Fatalf("symlink 目标必须 400 unsafe_path：%d %s", resp.StatusCode, body)
		}
	}
}

func TestWorkspaceMoveCrossDeviceFallback(t *testing.T) {
	root := t.TempDir()
	srcFile := filepath.Join(root, "f.txt")
	dstFile := filepath.Join(root, "moved.txt")
	if err := os.WriteFile(srcFile, []byte("cross-device"), 0o644); err != nil {
		t.Fatalf("write src: %v", err)
	}

	// 模拟 Windows ERROR_NOT_SAME_DEVICE (17) 回退复制+删除。
	fakeRename := func(string, string) error {
		return windowsErrNotSameDevice
	}
	if actionErr := movePathBetweenTargets(srcFile, dstFile, false, fakeRename); actionErr != nil {
		t.Fatalf("跨卷移动文件应回退成功：%v", actionErr)
	}
	got, err := os.ReadFile(dstFile)
	if err != nil || string(got) != "cross-device" {
		t.Fatalf("跨卷复制内容不对：%q %v", got, err)
	}
	if _, err := os.Stat(srcFile); !os.IsNotExist(err) {
		t.Fatalf("跨卷移动后原文件必须删除：%v", err)
	}

	// 目录跨卷移动（EXDEV）。
	srcDir := filepath.Join(root, "dirA")
	dstDir := filepath.Join(root, "dirB")
	writeFixtureFile(t, srcDir, "nested/k.txt", []byte("nested"))
	if actionErr := movePathBetweenTargets(srcDir, dstDir, true, func(string, string) error { return syscall.EXDEV }); actionErr != nil {
		t.Fatalf("跨卷移动目录应回退成功：%v", actionErr)
	}
	gotNested, err := os.ReadFile(filepath.Join(dstDir, "nested", "k.txt"))
	if err != nil || string(gotNested) != "nested" {
		t.Fatalf("目录跨卷复制内容不对：%q %v", gotNested, err)
	}
	if _, err := os.Stat(srcDir); !os.IsNotExist(err) {
		t.Fatalf("跨卷移动后源目录必须删除：%v", err)
	}
}
