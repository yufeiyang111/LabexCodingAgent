//go:build windows

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
)

func TestHelperUIHostPipeStub(t *testing.T) {
	if os.Getenv("LABEX_UI_HOST_STUB") != "1" {
		return
	}
	switch os.Getenv("LABEX_UI_HOST_STUB_MODE") {
	case "host_error":
		_ = desktop.WriteHostFrame(os.Stdout, desktop.HostMessage{
			Type:    desktop.HostEventError,
			Code:    "runtime_missing",
			Message: "WebView2 Runtime is missing",
		})
		os.Exit(2)
	default:
		if os.Args[len(os.Args)-1] != "--host" {
			_ = desktop.WriteHostFrame(os.Stdout, desktop.HostMessage{
				Type:    desktop.HostEventError,
				Message: "unexpected args",
			})
			os.Exit(3)
		}
		for _, a := range os.Args[1:] {
			if strings.Contains(a, "stub-secret-token") || strings.Contains(a, "127.0.0.1") {
				_ = desktop.WriteHostFrame(os.Stdout, desktop.HostMessage{
					Type:    desktop.HostEventError,
					Message: "secret leaked in args",
				})
				os.Exit(3)
			}
		}
		for _, kv := range os.Environ() {
			if strings.Contains(kv, "stub-secret-token") || strings.Contains(kv, "http://127.0.0.1:43999") {
				_ = desktop.WriteHostFrame(os.Stdout, desktop.HostMessage{
					Type:    desktop.HostEventError,
					Message: "secret leaked in env",
				})
				os.Exit(4)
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
}

func TestWindowsUIHostProcessRoundTripCallerCancelSafeAndNoSecretLeaks(t *testing.T) {
	t.Setenv("LABEX_UI_HOST_STUB", "1")
	t.Setenv("LABEX_UI_HOST_STUB_MODE", "ok")
	recordFile := filepath.Join(t.TempDir(), "commands.txt")
	t.Setenv("LABEX_UI_HOST_RECORD_FILE", recordFile)

	factory := &windowsUIHostProcessFactory{
		executable: os.Args[0],
		hostArgs:   []string{"-test.run=^TestHelperUIHostPipeStub$", "--", "--host"},
	}
	reqCtx, cancelReq := context.WithTimeout(context.Background(), 10*time.Second)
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
		Origin: "http://127.0.0.1:43999",
		URL:    "http://127.0.0.1:43999/",
		Token:  "stub-secret-token",
	}); err != nil {
		cancelReq()
		_ = proc.Stop(context.Background())
		t.Fatalf("Send bootstrap: %v", err)
	}
	// Open 请求 context 在启动完成后即取消，绝不能连带终止正在运行的 UI host。
	cancelReq()

	// 验证 Send(activate) 与并发 Wait/Stop 不死锁。
	if err := proc.Send(context.Background(), uiHostCommand{Type: uiHostCommandActivate}); err != nil {
		_ = proc.Stop(context.Background())
		t.Fatalf("host died after caller context cancel; Send(activate) failed: %v", err)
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
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		stopErrCh <- proc.Stop(stopCtx)
	}()

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(8 * time.Second):
		t.Fatal("concurrent Wait and Stop deadlocked")
	}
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
	text := string(raw)
	for _, want := range []string{
		"bootstrap|http://127.0.0.1:43999|http://127.0.0.1:43999/|stub-secret-token",
		"activate|||",
		"shutdown|||",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("host pipe missed %q; got:\n%s", want, text)
		}
	}
}

func TestWindowsUIHostProcessReadyErrorAndMissingExecutable(t *testing.T) {
	missingFactory := &windowsUIHostProcessFactory{
		executable: filepath.Join(t.TempDir(), "missing-labex-gui.exe"),
	}
	if _, err := missingFactory.Start(context.Background()); !errors.Is(err, desktop.ErrWindowHostUnavailable) {
		t.Fatalf("missing binary Start error = %v, want ErrWindowHostUnavailable", err)
	}

	t.Setenv("LABEX_UI_HOST_STUB", "1")
	t.Setenv("LABEX_UI_HOST_STUB_MODE", "host_error")
	errFactory := &windowsUIHostProcessFactory{
		executable: os.Args[0],
		hostArgs:   []string{"-test.run=^TestHelperUIHostPipeStub$", "--", "--host"},
	}
	proc, err := errFactory.Start(context.Background())
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = proc.Stop(context.Background()) }()

	readyErr := proc.Ready(context.Background())
	if readyErr == nil || !strings.Contains(readyErr.Error(), "runtime_missing") {
		t.Fatalf("Ready error = %v, want runtime_missing detail", readyErr)
	}
}

func TestDesktopServiceEnablesPlatformHostOnlyWhenGUIBinaryPresent(t *testing.T) {
	t.Setenv("LABEX_GUI_EXECUTABLE", t.TempDir()+"\\missing-labex-gui.exe")
	if uiHostBinaryAvailable() {
		t.Fatal("missing LABEX_GUI_EXECUTABLE must not report binary available")
	}
	hMissing := startServiceHarness(t, desktopServiceOptions{enablePlatformHost: true})
	if st := hMissing.status(t); st.WindowHostAvailable {
		t.Fatalf("WindowHostAvailable must be false when GUI binary missing: %+v", st)
	}
	if err := hMissing.client.OpenWindow(context.Background()); err == nil {
		t.Fatal("OpenWindow must fail when GUI binary missing")
	}

	fakeExe := t.TempDir() + "\\labex-gui.exe"
	if err := os.WriteFile(fakeExe, []byte("MZ"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LABEX_GUI_EXECUTABLE", fakeExe)
	if !uiHostBinaryAvailable() {
		t.Fatal("existing LABEX_GUI_EXECUTABLE must report binary available")
	}
	hPresent := startServiceHarness(t, desktopServiceOptions{enablePlatformHost: true})
	if st := hPresent.status(t); !st.WindowHostAvailable {
		t.Fatalf("WindowHostAvailable must be true when GUI binary present: %+v", st)
	}
}
