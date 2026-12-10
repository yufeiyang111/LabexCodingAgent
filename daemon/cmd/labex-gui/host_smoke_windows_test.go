//go:build windows

package main

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
)

// TestGUIHostProcessSmoke 在真实 Windows 桌面上启动 labex-gui --host，走完整控制管道，
// 断言宿主收到 bootstrap 后确实导航到 UI URL、收到 activate 后保持存活、收到 shutdown 后自行退出。
//
// 该测试会弹出真实 WebView2 窗口，因此默认跳过；设置 LABEX_GUI_HOST_SMOKE=1 才运行。
func TestGUIHostProcessSmoke(t *testing.T) {
	if os.Getenv("LABEX_GUI_HOST_SMOKE") != "1" {
		t.Skip("设置 LABEX_GUI_HOST_SMOKE=1 以运行真实 WebView2 宿主冒烟测试")
	}

	exe := buildGUIHostBinary(t)
	ui := newLoopbackUIServer(t)

	cmd := exec.Command(exe, "--host")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("stdin pipe: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatalf("stderr pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start host: %v", err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	})
	go drainToLog(t, stderr)

	ready, err := desktop.ReadHostFrame(stdout)
	if err != nil {
		t.Fatalf("read ready frame: %v", err)
	}
	if ready.Type != desktop.HostEventReady {
		t.Fatalf("首帧必须是 ready，实际 %+v", ready)
	}

	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	if err := desktop.WriteHostFrame(stdin, desktop.HostMessage{
		Type:   desktop.HostCommandBootstrap,
		Origin: ui.Origin,
		URL:    ui.URL,
		Token:  smokeBootstrapToken,
	}); err != nil {
		t.Fatalf("send bootstrap: %v", err)
	}
	assertHostAlive(t, exited, 4*time.Second, "bootstrap 之后")
	if hits := ui.Hits(); hits == 0 {
		t.Fatalf("宿主没有导航到 UI URL：本地服务端收到 0 次请求")
	}
	// pre-document 脚本必须在页面脚本之前注入，并把 token 交给页面。
	select {
	case got := <-ui.reported:
		if got.Origin != ui.Origin {
			t.Fatalf("注入的 origin = %q, want %q", got.Origin, ui.Origin)
		}
		if got.Token != smokeBootstrapToken {
			t.Fatalf("注入的 token = %q, want %q", got.Token, smokeBootstrapToken)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("页面没有收到 window.__LABEX_UI_BOOTSTRAP__：pre-document 注入未生效")
	}

	if err := desktop.WriteHostFrame(stdin, desktop.HostMessage{Type: desktop.HostCommandActivate}); err != nil {
		t.Fatalf("send activate: %v", err)
	}
	assertHostAlive(t, exited, 2*time.Second, "activate 之后")

	if err := desktop.WriteHostFrame(stdin, desktop.HostMessage{Type: desktop.HostCommandShutdown}); err != nil {
		t.Fatalf("send shutdown: %v", err)
	}
	select {
	case err := <-exited:
		if err != nil {
			t.Fatalf("shutdown 后宿主应以 0 退出，实际：%v", err)
		}
	case <-time.After(8 * time.Second):
		t.Fatalf("shutdown 后宿主未在 8s 内退出")
	}
}

const smokeBootstrapToken = "smoke-bootstrap-token"

// smokePage 在页面里读取宿主注入的一次性对象并回传给测试服务端，
// 用于证明 pre-document 脚本确实在页面脚本之前执行。
const smokePage = `<!doctype html><meta charset="utf-8"><title>smoke</title>
<h1>smoke</h1>
<script>
  var injected = window.__LABEX_UI_BOOTSTRAP__ || null;
  fetch('/report', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(injected || {})
  });
</script>`

type injectedBootstrap struct {
	Origin string `json:"origin"`
	Token  string `json:"token"`
}

type loopbackUI struct {
	URL      string
	Origin   string
	hits     atomic.Int64
	reported chan injectedBootstrap
}

func (l *loopbackUI) Hits() int64 { return l.hits.Load() }

func newLoopbackUIServer(t *testing.T) *loopbackUI {
	t.Helper()
	ui := &loopbackUI{reported: make(chan injectedBootstrap, 1)}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		ui.hits.Add(1)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, smokePage)
	})
	mux.HandleFunc("/report", func(w http.ResponseWriter, r *http.Request) {
		var payload injectedBootstrap
		_ = json.NewDecoder(r.Body).Decode(&payload)
		select {
		case ui.reported <- payload:
		default:
		}
		w.WriteHeader(http.StatusNoContent)
	})
	server := httptest.NewUnstartedServer(mux)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	server.Listener = listener
	server.Start()
	t.Cleanup(server.Close)

	ui.Origin = "http://" + listener.Addr().String()
	ui.URL = ui.Origin + "/"
	return ui
}

func buildGUIHostBinary(t *testing.T) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "labex-gui.exe")
	build := exec.Command("go", "build", "-trimpath", "-ldflags", "-H=windowsgui -s -w", "-o", exe, ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build host: %v\n%s", err, out)
	}
	return exe
}

func drainToLog(t *testing.T, r io.Reader) {
	t.Helper()
	buf := make([]byte, 4096)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			t.Logf("host stderr: %s", buf[:n])
		}
		if err != nil {
			return
		}
	}
}

// assertHostAlive 断言宿主在 d 内没有退出。
func assertHostAlive(t *testing.T, exited <-chan error, d time.Duration, stage string) {
	t.Helper()
	select {
	case err := <-exited:
		t.Fatalf("%s宿主提前退出：%v", stage, err)
	case <-time.After(d):
	}
}
