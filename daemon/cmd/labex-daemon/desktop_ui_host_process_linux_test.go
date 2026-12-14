//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/dirlock"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/linuxui"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

func TestHelperLinuxDesktopUIStub(t *testing.T) {
	if os.Getenv("LABEX_LINUX_UI_HOST_STUB") != "1" {
		return
	}
	if os.Getenv("LABEX_LINUX_UI_RUN_REAL") == "1" {
		if err := runDesktopUI(nil); err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			os.Exit(1)
		}
		os.Exit(0)
	}
	for _, a := range os.Args[1:] {
		if strings.Contains(a, "stub-secret-token") || strings.Contains(a, "127.0.0.1") {
			_ = desktop.WriteHostFrame(os.Stdout, desktop.HostMessage{
				Type:    desktop.HostEventError,
				Code:    "secret_leak",
				Message: "secret leaked in args",
			})
			os.Exit(3)
		}
	}
	_ = desktop.WriteHostFrame(os.Stdout, desktop.HostMessage{Type: desktop.HostEventReady})
	recordFile := os.Getenv("LABEX_UI_HOST_RECORD_FILE")
	var lines []string
	for {
		msg, err := desktop.ReadHostFrame(os.Stdin)
		if err != nil {
			break
		}
		lines = append(lines, string(msg.Type)+"|"+msg.Origin+"|"+msg.URL+"|"+msg.Token)
		if msg.Type == desktop.HostCommandShutdown {
			break
		}
	}
	if recordFile != "" {
		_ = os.WriteFile(recordFile, []byte(strings.Join(lines, "\n")), 0o600)
	}
	os.Exit(0)
}

func TestLinuxUIHostProcessPipeRoundTripNoSecretLeaks(t *testing.T) {
	t.Setenv("LABEX_LINUX_UI_HOST_STUB", "1")
	recordFile := filepath.Join(t.TempDir(), "linux-commands.txt")
	t.Setenv("LABEX_UI_HOST_RECORD_FILE", recordFile)

	factory := &linuxUIHostProcessFactory{
		executable: os.Args[0],
		hostArgs:   []string{"-test.run=^TestHelperLinuxDesktopUIStub$", "--", "desktop-ui"},
	}
	reqCtx, cancelReq := context.WithTimeout(context.Background(), 5*time.Second)
	proc, err := factory.Start(reqCtx)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := proc.Ready(reqCtx); err != nil {
		cancelReq()
		_ = proc.Stop(context.Background())
		t.Fatalf("Ready: %v", err)
	}
	if err := proc.Send(reqCtx, uiHostCommand{
		Type:   uiHostCommandBootstrap,
		Origin: "http://127.0.0.1:44123",
		URL:    "http://127.0.0.1:44123/",
		Token:  "stub-secret-token",
	}); err != nil {
		cancelReq()
		_ = proc.Stop(context.Background())
		t.Fatalf("Send bootstrap: %v", err)
	}
	cancelReq()

	if err := proc.Send(context.Background(), uiHostCommand{Type: uiHostCommandActivate}); err != nil {
		_ = proc.Stop(context.Background())
		t.Fatalf("Activate after caller ctx cancel failed: %v", err)
	}

	var wg sync.WaitGroup
	waitErrCh := make(chan error, 1)
	stopErrCh := make(chan error, 1)
	wg.Add(2)
	go func() {
		defer wg.Done()
		waitErrCh <- proc.Wait()
	}()
	go func() {
		defer wg.Done()
		time.Sleep(10 * time.Millisecond)
		stopCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		stopErrCh <- proc.Stop(stopCtx)
	}()
	wg.Wait()
	if err := <-waitErrCh; err != nil {
		t.Fatalf("Wait error: %v", err)
	}
	if err := <-stopErrCh; err != nil {
		t.Fatalf("Stop error: %v", err)
	}

	raw, err := os.ReadFile(recordFile)
	if err != nil {
		t.Fatalf("ReadFile record: %v", err)
	}
	for _, want := range []string{
		"bootstrap|http://127.0.0.1:44123|http://127.0.0.1:44123/|stub-secret-token",
		"activate|||",
		"shutdown|||",
	} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("linux pipe missed %q; got:\n%s", want, string(raw))
		}
	}
}

func TestDesktopServicePropagatesLinuxBrowserMissingAndHeadlessDiagnostics(t *testing.T) {
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/nonexistent")
	t.Setenv("LABEX_LINUX_UI_HOST_STUB", "1")
	t.Setenv("LABEX_LINUX_UI_RUN_REAL", "1")

	sessions := tray.NewUISessionManager(tray.UISessionConfig{})
	defer sessions.Close()

	// 1. Missing browser in PATH (with DISPLAY present) -> exact browser_missing diagnostic propagated via IPC.
	t.Setenv("DISPLAY", ":99")
	t.Setenv("WAYLAND_DISPLAY", "")
	t.Setenv("LABEX_LINUX_BROWSER", "")
	t.Setenv("PATH", t.TempDir())

	hMissingBrowser := startServiceHarness(t, desktopServiceOptions{
		uiHostFactory: &linuxUIHostProcessFactory{
			executable: os.Args[0],
			hostArgs:   []string{"-test.run=^TestHelperLinuxDesktopUIStub$", "--", "desktop-ui"},
		},
	})
	if st := hMissingBrowser.status(t); !st.WindowHostAvailable {
		t.Fatalf("Linux platform host must report WindowHostAvailable=true: %+v", st)
	}
	err := hMissingBrowser.client.OpenWindow(context.Background())
	if !errors.Is(err, desktop.ErrWindowHostUnavailable) {
		t.Fatalf("expected ErrWindowHostUnavailable, got %v", err)
	}
	if !strings.Contains(err.Error(), linuxui.ErrCodeBrowserMissing) || !strings.Contains(err.Error(), "labex-daemon desktop") {
		t.Fatalf("OpenWindow must surface exact browser_missing diagnostic, got: %v", err)
	}

	// 2. Missing DISPLAY and WAYLAND_DISPLAY -> exact no_graphical_session diagnostic.
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "")
	errNoDisplay := hMissingBrowser.client.OpenWindow(context.Background())
	if !errors.Is(errNoDisplay, desktop.ErrWindowHostUnavailable) || !strings.Contains(errNoDisplay.Error(), linuxui.ErrCodeNoGraphicalSession) {
		t.Fatalf("expected %s diagnostic, got: %v", linuxui.ErrCodeNoGraphicalSession, errNoDisplay)
	}

	if err := runDesktopUI([]string{"--no-sandbox"}); err == nil || !strings.Contains(err.Error(), "--no-sandbox") {
		t.Fatalf("runDesktopUI must reject --no-sandbox flag, got: %v", err)
	}
	if !uiHostBinaryAvailable() {
		t.Fatal("Linux uiHostBinaryAvailable must report true for current labex-daemon executable")
	}

	// 3. 当 desktop launcher 启动新 service 后遇到 browser_missing，必须清理自建 service 并释放 runtime.lock，
	// 且原样传回诊断文本。
	t.Setenv("DISPLAY", ":99")
	cfgRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)
	t.Setenv("LABEX_LINUX_UI_HOST_EXECUTABLE", os.Args[0])
	t.Setenv("LABEX_DESKTOP_SERVICE_PLATFORM_HOST", "1")
	launcher := newDesktopLauncher()
	launcher.executable = os.Args[0]
	launcher.serviceArgs = []string{"-test.run=^TestHelperLinuxDesktopServiceWithRealHost$"}
	launcher.env = stubEnv(cfgRoot,
		"DBUS_SESSION_BUS_ADDRESS=unix:path=/nonexistent",
		"DISPLAY=:99",
		"WAYLAND_DISPLAY=",
		"PATH="+t.TempDir(),
		"LABEX_LINUX_BROWSER=",
		"LABEX_DESKTOP_SERVICE_PLATFORM_HOST=1",
		"LABEX_LINUX_UI_HOST_EXECUTABLE="+os.Args[0],
		"LABEX_LINUX_UI_HOST_STUB=1",
		"LABEX_LINUX_UI_RUN_REAL=1",
	)
	var started *serviceProcess
	launcher.onServiceStarted = func(proc *serviceProcess) { started = proc }
	runErr := launcher.run()
	if !errors.Is(runErr, desktop.ErrWindowHostUnavailable) || !strings.Contains(runErr.Error(), linuxui.ErrCodeBrowserMissing) {
		t.Fatalf("launcher run must return browser_missing diagnostic, got: %v", runErr)
	}
	if started == nil {
		t.Fatal("expected launcher to start temporary desktop-service")
	}
	<-started.done
	if lock, lockErr := dirlock.AcquireRuntime(device.DefaultStateDir()); lockErr != nil {
		t.Fatalf("runtime.lock must be released after launcher cleanup: %v", lockErr)
	} else {
		_ = lock.Unlock()
	}
}

func TestHelperLinuxDesktopServiceWithRealHost(t *testing.T) {
	if os.Getenv("LABEX_DESKTOP_SERVICE_PLATFORM_HOST") != "1" {
		return
	}
	store, _ := useTestKeyringStore(t)
	err := runDesktopServiceWithOptions(context.Background(), nil, desktopServiceOptions{
		store: store,
		uiHostFactory: &linuxUIHostProcessFactory{
			executable: os.Args[0],
			hostArgs:   []string{"-test.run=^TestHelperLinuxDesktopUIStub$", "--", "desktop-ui"},
		},
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
	os.Exit(0)
}
