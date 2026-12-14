package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/dirlock"
)

// TestDesktopServiceHoldsRuntimeLockAndAnswersIPC 验证 desktop-service 取得
// runtime 锁后才监听 IPC，并可完成 ServiceStatus / OpenWindow / Shutdown 往返。
func TestDesktopServiceHoldsRuntimeLockAndAnswersIPC(t *testing.T) {
	cfgRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)
	_, _ = useTestKeyringStore(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	served := make(chan error, 1)
	go func() { served <- runDesktopServiceWithContext(ctx, nil) }()

	endpoint := desktop.Endpoint(device.DefaultStateDir())
	client := desktop.NewClient(endpoint)
	waitForService(t, client)

	// 运行期间 runtime 锁必须被 service 持有。
	if _, err := dirlock.AcquireRuntime(device.DefaultStateDir()); !errors.Is(err, dirlock.ErrRuntimeLocked) {
		t.Fatalf("desktop-service 运行期间必须持有 runtime 锁，实际：%v", err)
	}

	status, err := client.ServiceStatus(ctx)
	if err != nil {
		t.Fatalf("ServiceStatus: %v", err)
	}
	if status.DaemonVersion != device.EffectiveDaemonVersion() {
		t.Fatalf("ServiceStatus 版本不一致：%+v", status.DaemonVersion)
	}
	if status.WindowHostAvailable {
		t.Fatalf("G1 没有 host，WindowHostAvailable 必须为 false：%+v", status)
	}

	// G1 没有 host：OpenWindow 必须返回稳定错误，不能假报成功。
	if err := client.OpenWindow(ctx); !errors.Is(err, desktop.ErrWindowHostUnavailable) {
		t.Fatalf("G1 OpenWindow 必须返回 host-unavailable，实际：%v", err)
	}

	if err := client.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	select {
	case runErr := <-served:
		if runErr != nil {
			t.Fatalf("desktop-service 退出错误：%v", runErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Shutdown 后 desktop-service 未退出")
	}

	// 退出后 runtime 锁必须释放。
	lock, err := dirlock.AcquireRuntime(device.DefaultStateDir())
	if err != nil {
		t.Fatalf("desktop-service 退出后 runtime 锁必须释放：%v", err)
	}
	_ = lock.Unlock()
}

// TestDesktopServiceRefusesSecondInstance 验证第二个 desktop-service 不会接管
// 已存在 service 的端点，也不会静默并行运行。
func TestDesktopServiceRefusesSecondInstance(t *testing.T) {
	cfgRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)
	_, _ = useTestKeyringStore(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	served := make(chan error, 1)
	go func() { served <- runDesktopServiceWithContext(ctx, nil) }()

	client := desktop.NewClient(desktop.Endpoint(device.DefaultStateDir()))
	waitForService(t, client)

	secondCtx, secondCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer secondCancel()
	if err := runDesktopServiceWithContext(secondCtx, nil); !errors.Is(err, dirlock.ErrRuntimeLocked) {
		t.Fatalf("第二个 desktop-service 必须因 runtime 锁失败，实际：%v", err)
	}

	if err := client.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	select {
	case <-served:
	case <-time.After(3 * time.Second):
		t.Fatal("第一个 desktop-service 未退出")
	}
}

// TestDesktopLauncherConnectsToExistingServiceAndNeverClosesIt 验证 launcher
// 连接到调用前已存在的 service 时只发送 OpenWindow，不擅自关闭该 service。
func TestDesktopLauncherConnectsToExistingServiceAndNeverClosesIt(t *testing.T) {
	cfgRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)
	_, _ = useTestKeyringStore(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	served := make(chan error, 1)
	go func() { served <- runDesktopServiceWithContext(ctx, nil) }()

	client := desktop.NewClient(desktop.Endpoint(device.DefaultStateDir()))
	waitForService(t, client)

	// G1 没有 host：launcher 必须把 host-unavailable 原样报告出来。
	err := runDesktop(nil)
	if !errors.Is(err, desktop.ErrWindowHostUnavailable) {
		t.Fatalf("launcher 必须报告 host-unavailable，实际：%v", err)
	}

	// 调用前已存在的 service 必须仍在运行。
	if _, statusErr := client.ServiceStatus(ctx); statusErr != nil {
		t.Fatalf("launcher 不得关闭调用前已存在的 service：%v", statusErr)
	}

	if err := client.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	select {
	case <-served:
	case <-time.After(3 * time.Second):
		t.Fatal("desktop-service 未退出")
	}
}

// TestDesktopLauncherStartsStubServiceAndCleansItUp 验证无 service 时 launcher
// 启动最小 service，收到 host-unavailable 后只关闭本次新建的 stub，并在返回前
// 等到子进程真正退出、runtime 锁已释放。
func TestDesktopLauncherStartsStubServiceAndCleansItUp(t *testing.T) {
	if testing.Short() {
		t.Skip("需要重新执行自身二进制")
	}
	cfgRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)

	stateDir := device.DefaultStateDir()

	launcher := newDesktopLauncher()
	launcher.executable = os.Args[0]
	launcher.serviceArgs = []string{"-test.run=^TestHelperDesktopServiceStub$"}
	launcher.env = stubEnv(cfgRoot, "LABEX_DESKTOP_SERVICE_STUB=1")

	var started *serviceProcess
	launcher.onServiceStarted = func(proc *serviceProcess) { started = proc }

	// G1 没有 host：stub 返回 host-unavailable，launcher 必须关闭 stub 并等锁释放。
	err := launcher.run()
	if !errors.Is(err, desktop.ErrWindowHostUnavailable) {
		t.Fatalf("launcher 必须报告 host-unavailable，实际：%v", err)
	}
	if started == nil {
		t.Fatal("launcher 必须真的启动过子进程")
	}

	// launcher 返回的这一刻就必须满足：子进程已退出、runtime 锁可立即重新取得。
	// 端点不可连接只说明 IPC 关闭，不能替代这两个断言。
	select {
	case <-started.done:
	default:
		t.Fatal("launcher 返回时子进程必须已经退出，不能依赖之后碰巧完成的异步清理")
	}
	lock, err := dirlock.AcquireRuntime(stateDir)
	if err != nil {
		t.Fatalf("launcher 返回时 runtime 锁必须已释放：%v", err)
	}
	_ = lock.Unlock()
}

// TestHelperDesktopServiceStub 作为 launcher 启动的最小 desktop-service stub。
func TestHelperDesktopServiceStub(t *testing.T) {
	if os.Getenv("LABEX_DESKTOP_SERVICE_STUB") != "1" {
		return
	}
	_, _ = useTestKeyringStore(t)
	// marker 用于证明「launcher 是否真的启动过子进程」；不设置时不写。
	if marker := os.Getenv("LABEX_DESKTOP_SERVICE_MARKER"); marker != "" {
		if err := os.WriteFile(marker, []byte("started"), 0o600); err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			os.Exit(1)
		}
	}
	if err := runDesktopServiceWithContext(context.Background(), nil); err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
	os.Exit(0)
}

// TestDesktopLauncherReportsStartupFailureInsteadOfSleeping 验证 service 启动
// 失败时 launcher 报告真实错误，而不是用固定 sleep 猜启动完成。
func TestDesktopLauncherReportsStartupFailureInsteadOfSleeping(t *testing.T) {
	cfgRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)

	launcher := newDesktopLauncher()
	launcher.executable = filepath.Join(t.TempDir(), "does-not-exist")
	launcher.serviceArgs = nil

	start := time.Now()
	err := launcher.run()
	if err == nil {
		t.Fatal("service 无法启动时 launcher 必须报错")
	}
	if !errors.Is(err, desktop.ErrServiceUnavailable) {
		t.Fatalf("启动失败必须以 connect 错误上报，实际：%v", err)
	}
	if elapsed := time.Since(start); elapsed > launcherReadyTimeout+2*time.Second {
		t.Fatalf("启动失败应在超时内报告，而不是长时间等待：%v", elapsed)
	}
}

// TestUsageListsDesktopCommandsAndKeepsLegacyEntries 验证帮助文本包含新命令且
// 旧子命令说明未被删除。
func TestUsageListsDesktopCommandsAndKeepsLegacyEntries(t *testing.T) {
	oldStderr := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = w
	usage()
	_ = w.Close()
	os.Stderr = oldStderr
	buf := make([]byte, 8192)
	n, _ := r.Read(buf)
	text := string(buf[:n])
	_ = r.Close()

	for _, want := range []string{
		"pair", "run", "tray", "status", "unpair",
		"desktop", "desktop-service",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("usage 必须列出 %s：\n%s", want, text)
		}
	}
}

func waitForService(t *testing.T, client *desktop.Client) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		_, err := client.ServiceStatus(ctx)
		cancel()
		if err == nil {
			return
		}
		lastErr = err
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("desktop-service 未在 3s 内就绪：%v", lastErr)
}
