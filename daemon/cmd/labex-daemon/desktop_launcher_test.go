package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/dirlock"
)

// stubEnv 返回启动测试 helper 子进程所需的最小环境。
func stubEnv(cfgRoot string, extra ...string) []string {
	env := append(os.Environ(),
		"LOCALAPPDATA="+cfgRoot,
		"XDG_CONFIG_HOME="+cfgRoot,
	)
	return append(env, extra...)
}

// TestLauncherStartsServiceOnlyWhenProbeSaysUnavailable 固化启动决策：
// 只有明确的 service_unavailable 才允许启动新实例。
func TestLauncherStartsServiceOnlyWhenProbeSaysUnavailable(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"明确无 service", desktop.ErrServiceUnavailable, true},
		{"包装后的无 service", fmt.Errorf("状态探测失败：%w", desktop.ErrServiceUnavailable), true},
		{"端点拒绝访问", desktop.ErrServiceAccessDenied, false},
		{"端点存在但未响应", desktop.ErrServiceNotResponding, false},
		{"无法归类的连接失败", desktop.ErrConnectFailed, false},
		{"协议版本不兼容", desktop.ErrVersionMismatch, false},
		{"帧格式错误", desktop.ErrBadFrame, false},
		{"非协议错误", errors.New("boom"), false},
	}
	for _, tc := range cases {
		if got := mayStartService(tc.err); got != tc.want {
			t.Fatalf("%s：mayStartService 必须是 %v，实际 %v", tc.name, tc.want, got)
		}
	}
}

// TestLauncherDoesNotStartServiceWhenEndpointDoesNotRespond 验证端点存在但
// 不应答时 launcher 直接报错退出，不另起一个 desktop-service。
func TestLauncherDoesNotStartServiceWhenEndpointDoesNotRespond(t *testing.T) {
	cfgRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)

	marker := filepath.Join(t.TempDir(), "started")
	launcher := newDesktopLauncher()
	launcher.executable = os.Args[0]
	launcher.serviceArgs = []string{"-test.run=^TestHelperDesktopServiceStub$"}
	launcher.env = stubEnv(cfgRoot,
		"LABEX_DESKTOP_SERVICE_STUB=1",
		"LABEX_DESKTOP_SERVICE_MARKER="+marker,
	)
	launcher.requestTimeout = 300 * time.Millisecond

	endpoint := desktop.Endpoint(device.DefaultStateDir())
	listener, err := desktop.Listen(endpoint)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer func() { _ = listener.Close() }()
	// 刻意不 Accept：端点上确实有监听者，但永远不会应答。

	err = launcher.run()
	if !errors.Is(err, desktop.ErrServiceNotResponding) {
		t.Fatalf("端点未响应时必须报告 ErrServiceNotResponding，实际：%v", err)
	}
	if errors.Is(err, desktop.ErrServiceUnavailable) {
		t.Fatalf("端点未响应不得被折叠成「无 service」：%v", err)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("端点已被占用时不得启动新的 desktop-service")
	}
}

// TestLauncherDoesNotStartServiceOnProtocolVersionMismatch 验证已有 service
// 返回不兼容协议版本时 launcher 报错退出，不启动第二个实例。
func TestLauncherDoesNotStartServiceOnProtocolVersionMismatch(t *testing.T) {
	cfgRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)

	marker := filepath.Join(t.TempDir(), "started")
	launcher := newDesktopLauncher()
	launcher.executable = os.Args[0]
	launcher.serviceArgs = []string{"-test.run=^TestHelperDesktopServiceStub$"}
	launcher.env = stubEnv(cfgRoot,
		"LABEX_DESKTOP_SERVICE_STUB=1",
		"LABEX_DESKTOP_SERVICE_MARKER="+marker,
	)

	endpoint := desktop.Endpoint(device.DefaultStateDir())
	listener, err := desktop.Listen(endpoint)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer func() { _ = listener.Close() }()
	serveIncompatibleVersion(listener)

	err = launcher.run()
	if !errors.Is(err, desktop.ErrVersionMismatch) {
		t.Fatalf("协议版本不兼容时必须报告 ErrVersionMismatch，实际：%v", err)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("协议版本不兼容时不得启动新的 desktop-service")
	}
}

// TestLauncherWaitReadyPreservesNotResponding 验证启动等待失败时保留原始
// 错误分类，不把所有等待失败都映射为 service_unavailable。
func TestLauncherWaitReadyPreservesNotResponding(t *testing.T) {
	cfgRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)

	endpoint := desktop.Endpoint(device.DefaultStateDir())
	listener, err := desktop.Listen(endpoint)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer func() { _ = listener.Close() }()

	launcher := newDesktopLauncher()
	launcher.requestTimeout = 200 * time.Millisecond
	launcher.readyTimeout = 600 * time.Millisecond

	// 一个不会应答的子进程句柄：waitReady 走到超时也不能把错误折叠成 unavailable。
	proc := startNeverReadyProcess(t)
	defer proc.kill()

	_, err = launcher.waitReady(desktop.NewClient(endpoint), proc)
	if !errors.Is(err, desktop.ErrServiceNotResponding) {
		t.Fatalf("启动等待必须以 ErrServiceNotResponding 结束，实际：%v", err)
	}
	if errors.Is(err, desktop.ErrServiceUnavailable) {
		t.Fatalf("启动等待失败不得映射为 ErrServiceUnavailable：%v", err)
	}
}

// TestConcurrentLaunchersDoNotShutDownEachOthersService 用同步屏障让两个
// launcher 都先观察到「无 service」再同时启动，验证后手不得关掉先手的 service。
func TestConcurrentLaunchersDoNotShutDownEachOthersService(t *testing.T) {
	cfgRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)

	stateDir := device.DefaultStateDir()
	endpoint := desktop.Endpoint(stateDir)

	gate := make(chan struct{})
	var atBarrier atomic.Int32
	var mu sync.Mutex
	var started []*serviceProcess

	newLauncher := func() *desktopLauncher {
		launcher := newDesktopLauncher()
		launcher.executable = os.Args[0]
		launcher.serviceArgs = []string{"-test.run=^TestHelperDesktopServiceWithHostStub$"}
		launcher.env = stubEnv(cfgRoot, "LABEX_DESKTOP_SERVICE_HOST_STUB=1")
		launcher.beforeStart = func() {
			atBarrier.Add(1)
			<-gate
		}
		launcher.onServiceStarted = func(proc *serviceProcess) {
			mu.Lock()
			started = append(started, proc)
			mu.Unlock()
		}
		return launcher
	}

	t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		for _, proc := range started {
			proc.kill()
		}
	})

	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		launcher := newLauncher()
		go func() { results <- launcher.run() }()
	}

	// 两个 launcher 都必须在启动子进程前到达屏障：这保证它们都先做了探测，
	// 而不是靠概率撞上「另一个还没起来」。
	deadline := time.Now().Add(5 * time.Second)
	for atBarrier.Load() < 2 {
		if time.Now().After(deadline) {
			close(gate)
			t.Fatalf("两个 launcher 未同时到达启动屏障，到达数：%d", atBarrier.Load())
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(gate)

	for i := 0; i < 2; i++ {
		if err := <-results; err != nil {
			t.Fatalf("并发 launcher 必须共用同一个 service，实际：%v", err)
		}
	}

	mu.Lock()
	procs := append([]*serviceProcess(nil), started...)
	mu.Unlock()
	if len(procs) != 2 {
		t.Fatalf("两个 launcher 都必须真的启动过子进程，实际 %d 个", len(procs))
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	status, err := desktop.NewClient(endpoint).ServiceStatus(ctx)
	if err != nil {
		t.Fatalf("并发启动后 service 必须仍在运行（后手不得关闭先手的 service）：%v", err)
	}

	var owner *serviceProcess
	for _, proc := range procs {
		if proc.pid == status.PID {
			owner = proc
			continue
		}
		select {
		case <-proc.done:
		default:
			t.Fatalf("未取得 runtime 锁的子进程必须已退出，pid %d 仍在运行", proc.pid)
		}
	}
	if owner == nil {
		t.Fatalf("应答的 service pid %d 不属于任何一个 launcher 启动的子进程", status.PID)
	}

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	if err := desktop.NewClient(endpoint).Shutdown(shutdownCtx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	select {
	case <-owner.done:
	case <-time.After(5 * time.Second):
		t.Fatal("service 未在 Shutdown 后退出")
	}
	waitForRuntimeLockReleased(t, stateDir)
}

// serveIncompatibleVersion 用不兼容的协议版本应答一个请求。
func serveIncompatibleVersion(listener net.Listener) {
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		req, err := desktop.ReadFrame(conn)
		if err != nil {
			return
		}
		_ = desktop.WriteFrame(conn, desktop.Envelope{
			Version: desktop.ProtocolVersion + 1,
			ID:      req.ID,
			Command: req.Command,
		})
	}()
}

// waitForRuntimeLockReleased 轮询到 runtime 锁可立即取得为止。
func waitForRuntimeLockReleased(t *testing.T, stateDir string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		lock, err := dirlock.AcquireRuntime(stateDir)
		if err == nil {
			_ = lock.Unlock()
			return
		}
		lastErr = err
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("runtime 锁未释放：%v", lastErr)
}

// TestStopOwnedWaitsForProcessExitAndLockRelease 验证清理自建 stub 时以子进程
// 退出为准，而不是「IPC 端点连不上」就算完成。
//
// stub 收到 Shutdown 后先关闭 IPC、再故意拖延退出：若 launcher 只探测端点，
// 会在进程仍存活、runtime 锁仍被持有时返回。
func TestStopOwnedWaitsForProcessExitAndLockRelease(t *testing.T) {
	cfgRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)

	stateDir := device.DefaultStateDir()
	launcher := newDesktopLauncher()
	launcher.executable = os.Args[0]
	launcher.serviceArgs = []string{"-test.run=^TestHelperDesktopServiceSlowExitStub$"}
	launcher.env = stubEnv(cfgRoot, "LABEX_DESKTOP_SERVICE_SLOW_EXIT=1")

	proc, err := launcher.startService()
	if err != nil {
		t.Fatalf("startService: %v", err)
	}
	client := desktop.NewClient(desktop.Endpoint(stateDir))
	if _, readyErr := launcher.waitReady(client, proc); readyErr != nil {
		proc.kill()
		t.Fatalf("waitReady: %v", readyErr)
	}

	if err := launcher.stopOwned(proc, client, stateDir); err != nil {
		proc.kill()
		t.Fatalf("stopOwned: %v", err)
	}

	// stopOwned 返回后必须立刻满足：子进程已退出、runtime 锁可立即取得。
	select {
	case <-proc.done:
	default:
		proc.kill()
		t.Fatal("stopOwned 返回时子进程必须已经退出")
	}
	lock, err := dirlock.AcquireRuntime(stateDir)
	if err != nil {
		t.Fatalf("stopOwned 返回时 runtime 锁必须已释放：%v", err)
	}
	_ = lock.Unlock()
}

// TestHelperDesktopServiceSlowExitStub 收到 Shutdown 后先关闭 IPC，再拖延退出，
// 用于验证 launcher 的清理必须等进程真正退出。
func TestHelperDesktopServiceSlowExitStub(t *testing.T) {
	if os.Getenv("LABEX_DESKTOP_SERVICE_SLOW_EXIT") != "1" {
		return
	}
	store, _ := useTestKeyringStore(t)
	if err := runDesktopServiceWithOptions(context.Background(), nil, desktopServiceOptions{store: store}); err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
	// 端点已关闭、runtime 锁仍被持有：模拟进程收尾慢于 IPC 关闭。
	time.Sleep(700 * time.Millisecond)
	os.Exit(0)
}

// startNeverReadyProcess 启动一个只挂起、不应答 IPC 的子进程。
func startNeverReadyProcess(t *testing.T) *serviceProcess {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperDesktopServiceHang$")
	cmd.Env = stubEnv(t.TempDir(), "LABEX_DESKTOP_SERVICE_HANG=1")
	if err := cmd.Start(); err != nil {
		t.Fatalf("启动挂起子进程失败：%v", err)
	}
	proc := &serviceProcess{cmd: cmd, pid: cmd.Process.Pid, done: make(chan struct{})}
	go func() {
		defer close(proc.done)
		proc.err = cmd.Wait()
	}()
	return proc
}

// TestHelperDesktopServiceHang 挂起直到被终止，用于验证等待循环的错误分类。
func TestHelperDesktopServiceHang(t *testing.T) {
	if os.Getenv("LABEX_DESKTOP_SERVICE_HANG") != "1" {
		return
	}
	time.Sleep(30 * time.Second)
	os.Exit(0)
}

// TestHelperDesktopServiceWithHostStub 作为 launcher 启动的、带窗口 host 的
// desktop-service stub：OpenWindow 成功，用于验证并发 launcher 共用同一个 service。
func TestHelperDesktopServiceWithHostStub(t *testing.T) {
	if os.Getenv("LABEX_DESKTOP_SERVICE_HOST_STUB") != "1" {
		return
	}
	store, _ := useTestKeyringStore(t)
	opts := desktopServiceOptions{store: store, openWindow: func() error { return nil }}
	if err := runDesktopServiceWithOptions(context.Background(), nil, opts); err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
	os.Exit(0)
}
