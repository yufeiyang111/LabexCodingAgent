//go:build linux

package linuxui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestCreatePrivateProfileDirMode0700(t *testing.T) {
	dir, err := CreatePrivateProfileDir()
	if err != nil {
		t.Fatalf("CreatePrivateProfileDir: %v", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	info, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("Stat profileDir: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o700 {
		t.Fatalf("profileDir mode = %o, want 0700", perm)
	}
}

func TestStartPlatformBrowserClassifiesMissingSharedLibAndCleansTempProfile(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("TMPDIR", tmpHome)
	t.Setenv("DISPLAY", ":99")

	fakeChrome := filepath.Join(t.TempDir(), "fake-chrome")
	script := "#!/bin/sh\n" +
		"echo 'chrome: error while loading shared libraries: libmissing_test.so.1: cannot open shared object file: No such file or directory' >&2\n" +
		"exit 127\n"
	if err := os.WriteFile(fakeChrome, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LABEX_LINUX_BROWSER", fakeChrome)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := startPlatformBrowser(ctx)
	var pErr *PreflightError
	if !errors.As(err, &pErr) || pErr.Code != ErrCodeSharedLibraryMissing {
		t.Fatalf("expected %q, got %v", ErrCodeSharedLibraryMissing, err)
	}
	if !strings.Contains(pErr.Message, "libmissing_test.so.1") {
		t.Fatalf("expected missing lib name in error: %s", pErr.Message)
	}
	entries, readErr := os.ReadDir(tmpHome)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if len(entries) != 0 {
		t.Fatalf("expected temp profile cleaned on startup error, remaining: %v", entries)
	}
}

func TestStartPlatformBrowserKillsProcessGroupAndDeletesProfile(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("TMPDIR", tmpHome)
	t.Setenv("DISPLAY", ":99")

	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var req struct {
				ID     int64  `json:"id"`
				Method string `json:"method"`
			}
			_ = json.Unmarshal(raw, &req)
			_ = conn.WriteJSON(map[string]any{"id": req.ID, "result": map[string]any{}})
		}
	}))
	defer srv.Close()

	portStr := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")
	helperPIDFile := filepath.Join(t.TempDir(), "helper.pid")

	fakeChrome := filepath.Join(t.TempDir(), "fake-chrome-live")
	script := fmt.Sprintf(`#!/bin/sh
profile=""
for arg in "$@"; do
  case "$arg" in
    --user-data-dir=*) profile="${arg#--user-data-dir=}" ;;
  esac
done
sleep 60 &
echo "$!" > %q
printf "%s\n/devtools/browser/fake\n" > "${profile}/DevToolsActivePort"
wait
`, helperPIDFile, portStr)
	if err := os.WriteFile(fakeChrome, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LABEX_LINUX_BROWSER", fakeChrome)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sess, err := startPlatformBrowser(ctx)
	if err != nil {
		t.Fatalf("startPlatformBrowser: %v", err)
	}
	profileDir := sess.(*linuxBrowserSession).profileDir
	info, err := os.Stat(profileDir)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("live profileDir missing or wrong mode: %v", err)
	}

	rawPID, err := os.ReadFile(helperPIDFile)
	if err != nil {
		_ = sess.KillAndWait(time.Second)
		_ = sess.CleanupProfile()
		t.Fatalf("read helper pid: %v", err)
	}
	helperPID, err := strconv.Atoi(strings.TrimSpace(string(rawPID)))
	if err != nil {
		t.Fatalf("parse helper pid %q: %v", string(rawPID), err)
	}

	_ = sess.CDP().Close()
	if err := sess.KillAndWait(300 * time.Millisecond); err != nil {
		t.Fatalf("KillAndWait: %v", err)
	}
	if err := sess.CleanupProfile(); err != nil {
		t.Fatalf("CleanupProfile: %v", err)
	}

	// 验证同组子进程 (sleep 60) 已被信号杀死且 profile 目录已清除。
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(helperPID, 0); errors.Is(err, syscall.ESRCH) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := syscall.Kill(helperPID, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("subprocess pid %d in browser process group survived KillAndWait (err=%v)", helperPID, err)
	}
	if _, statErr := os.Stat(profileDir); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("temporary profile dir %s still exists after CleanupProfile: %v", profileDir, statErr)
	}
}
