package main

import (
	"bytes"
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/dirlock"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

// faultyListener 包装真实 net.Listener，允许测试在指定时刻向 Accept 注入错误，
// 从而覆盖 desktop-service 的 IPC Serve 异常退出路径。
type faultyListener struct {
	net.Listener
	mu      sync.Mutex
	failErr error
}

func (f *faultyListener) Accept() (net.Conn, error) {
	conn, err := f.Listener.Accept()
	if err != nil {
		f.mu.Lock()
		injected := f.failErr
		f.mu.Unlock()
		if injected != nil {
			return nil, injected
		}
	}
	return conn, err
}

func (f *faultyListener) injectError(err error) {
	f.mu.Lock()
	f.failErr = err
	f.mu.Unlock()
	_ = f.Listener.Close()
}

// TestContextCancelShutdownEnforcesSameOrder 验证父 context/信号取消退出时，
// 同样严格遵守 §5.1 的停止顺序：先排空并等待在途工作，再关 HTTP/IPC，再放目录锁，
// 最后放 runtime 锁。
func TestContextCancelShutdownEnforcesSameOrder(t *testing.T) {
	deviceSrv := newTestDeviceServer(t, 0)

	var openCalls atomic.Int32
	httpEntered := make(chan struct{}, 1)
	httpRelease := make(chan struct{})
	runtimeEntered := make(chan struct{}, 1)
	runtimeRelease := make(chan struct{})

	h := startServiceHarness(t, desktopServiceOptions{
		openWindow: func() error {
			openCalls.Add(1)
			return nil
		},
		startUI: func(hub *tray.StateHub) (desktopUIServer, error) {
			realUI, err := tray.StartUIServer(hub)
			if err != nil {
				return nil, err
			}
			return &barrierUIServer{real: realUI, entered: httpEntered, release: httpRelease}, nil
		},
		onBeforeRuntimeUnlock: func() {
			select {
			case runtimeEntered <- struct{}{}:
			default:
			}
			<-runtimeRelease
		},
	})
	t.Cleanup(func() {
		closeOnceSafe(httpRelease)
		closeOnceSafe(runtimeRelease)
	})

	h.waitState(t, tray.ConnectionStateUnpaired)
	workDir := newTestWorkspace(t)
	writeTestConfig(t, h.stateDir, []device.Binding{{ProjectID: 42, LocalPath: workDir}})
	saveTestCredentials(t, h.store, deviceSrv.srv.URL)
	h.waitStatus(t, device.StateConnected, true)

	dashboardURL := h.service.hub.Snapshot().DashboardURL
	keepConn, err := desktop.Dial(context.Background(), h.endpoint)
	if err != nil {
		t.Fatalf("Dial(keepConn): %v", err)
	}
	defer func() { _ = keepConn.Close() }()

	releaseWork, ok := h.service.trackWork()
	if !ok {
		t.Fatal("运行中必须能登记在途同步工作")
	}
	workReleased := false
	defer func() {
		if !workReleased {
			releaseWork()
		}
	}()

	// 通过父 context 取消触发退出（模拟 OS 信号/SIGINT/SIGTERM）。
	h.cancel()

	// 等主循环进入 stopAccepting：由于没有 sleep 猜调度，以 hub.AcceptingRequests 变为 false 为准。
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && h.service.hub.AcceptingRequests() {
		time.Sleep(time.Millisecond)
	}
	if h.service.hub.AcceptingRequests() {
		t.Fatal("context 取消后必须同步停止接受只读 UI 请求")
	}
	if h.service.trackWorkAllowed() {
		t.Fatal("context 取消后不得继续接受新同步工作")
	}
	assertHTTPStatus503(t, dashboardURL+"api/status")
	assertIPCStatusOK(t, keepConn, "ctx-keep-1")

	openErr := h.client.OpenWindow(context.Background())
	if !errors.Is(openErr, desktop.ErrServiceStopping) {
		t.Fatalf("context 取消后 OpenWindow 必须返回 ErrServiceStopping，实际：%v", openErr)
	}
	if got := openCalls.Load(); got != 0 {
		t.Fatalf("context 取消后不得调用 OpenWindow handler，实际调用 %d 次", got)
	}
	assertDirAndRuntimeLocked(t, h.stateDir, "dev-service-1", workDir, "context 取消后在途工作未完成时")

	// 放行在途写盘 → 进入 HTTP 关闭 → 放行 HTTP 关闭 → IPC 断开 → 放行 runtime 锁。
	releaseWork()
	workReleased = true
	awaitSignal(t, httpEntered, "context 退出在途工作结束后必须进入 HTTP 关闭")
	assertDirAndRuntimeLocked(t, h.stateDir, "dev-service-1", workDir, "HTTP 未关闭完成时")

	closeOnceSafe(httpRelease)
	awaitSignal(t, runtimeEntered, "HTTP/IPC 关闭完成后必须释放目录锁并进入 runtime 解锁前钩子")
	assertHTTPClosed(t, dashboardURL+"api/status")
	assertIPCUnavailable(t, h.endpoint)

	if err := lockUnlock(h.stateDir, "dev-service-1", workDir); err != nil {
		t.Fatalf("HTTP/IPC 关闭完成后目录锁必须已释放：%v", err)
	}
	if _, err := dirlock.AcquireRuntime(h.stateDir); !errors.Is(err, dirlock.ErrRuntimeLocked) {
		t.Fatalf("目录锁释放后 runtime 锁仍须持有，实际：%v", err)
	}

	closeOnceSafe(runtimeRelease)
	select {
	case err := <-h.done:
		h.exited = true
		if err != nil {
			t.Fatalf("context 取消退出不应返回错误：%v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("desktop-service 未退出")
	}
	waitForRuntimeLockReleased(t, h.stateDir)
}

// TestServeErrorShutdownEnforcesSameOrder 验证 IPC Serve 异常返回错误时，
// 依然等在途工作收尾、关闭 HTTP 并清理 IPC 活动连接之后才释放目录锁与 runtime 锁，
// 且最终返回该 Serve 错误。
func TestServeErrorShutdownEnforcesSameOrder(t *testing.T) {
	deviceSrv := newTestDeviceServer(t, 0)

	var fl *faultyListener
	httpEntered := make(chan struct{}, 1)
	httpRelease := make(chan struct{})
	runtimeEntered := make(chan struct{}, 1)
	runtimeRelease := make(chan struct{})
	errInjected := errors.New("injected listener failure")

	h := startServiceHarness(t, desktopServiceOptions{
		listenIPC: func(endpoint string, handlers desktop.Handlers) (*desktop.Server, error) {
			raw, err := desktop.Listen(endpoint)
			if err != nil {
				return nil, err
			}
			fl = &faultyListener{Listener: raw}
			return desktop.NewServerWithListener(endpoint, fl, handlers)
		},
		startUI: func(hub *tray.StateHub) (desktopUIServer, error) {
			realUI, err := tray.StartUIServer(hub)
			if err != nil {
				return nil, err
			}
			return &barrierUIServer{real: realUI, entered: httpEntered, release: httpRelease}, nil
		},
		onBeforeRuntimeUnlock: func() {
			select {
			case runtimeEntered <- struct{}{}:
			default:
			}
			<-runtimeRelease
		},
	})
	t.Cleanup(func() {
		closeOnceSafe(httpRelease)
		closeOnceSafe(runtimeRelease)
	})

	h.waitState(t, tray.ConnectionStateUnpaired)
	workDir := newTestWorkspace(t)
	writeTestConfig(t, h.stateDir, []device.Binding{{ProjectID: 42, LocalPath: workDir}})
	saveTestCredentials(t, h.store, deviceSrv.srv.URL)
	h.waitStatus(t, device.StateConnected, true)

	dashboardURL := h.service.hub.Snapshot().DashboardURL
	keepConn, err := desktop.Dial(context.Background(), h.endpoint)
	if err != nil {
		t.Fatalf("Dial(keepConn): %v", err)
	}
	defer func() { _ = keepConn.Close() }()

	releaseWork, ok := h.service.trackWork()
	if !ok {
		t.Fatal("运行中必须能登记在途工作")
	}
	workReleased := false
	defer func() {
		if !workReleased {
			releaseWork()
		}
	}()

	// 注入 Serve 异常：Accept 报错，IPC listener 立即失效，但其余资源必须按顺序收尾。
	fl.injectError(errInjected)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && h.service.hub.AcceptingRequests() {
		time.Sleep(time.Millisecond)
	}
	if h.service.hub.AcceptingRequests() {
		t.Fatal("Serve 异常退出后必须禁止只读 UI 新请求")
	}
	assertHTTPStatus503(t, dashboardURL+"api/status")
	assertDirAndRuntimeLocked(t, h.stateDir, "dev-service-1", workDir, "Serve 退出但在途写盘未结束时")

	// 放行在途写盘 → HTTP 关闭尚未完成前，锁仍不得释放。
	releaseWork()
	workReleased = true
	awaitSignal(t, httpEntered, "Serve 异常路径也必须进入 HTTP 关闭")
	assertDirAndRuntimeLocked(t, h.stateDir, "dev-service-1", workDir, "Serve 异常路径 HTTP 未关完时")

	// 放行 HTTP 关闭 → 活动 IPC 连接仍须被 Server.Close() 清理。
	closeOnceSafe(httpRelease)
	_ = keepConn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := desktop.ReadFrame(keepConn); err == nil {
		t.Fatal("Serve 异常退出收尾时仍须关闭已建立的 IPC 连接")
	}
	awaitSignal(t, runtimeEntered, "HTTP 与活动 IPC 清理完成后才可释放目录锁")
	assertHTTPClosed(t, dashboardURL+"api/status")

	if err := lockUnlock(h.stateDir, "dev-service-1", workDir); err != nil {
		t.Fatalf("目录锁必须在清理完成后释放：%v", err)
	}
	if _, err := dirlock.AcquireRuntime(h.stateDir); !errors.Is(err, dirlock.ErrRuntimeLocked) {
		t.Fatalf("runtime 锁必须最后释放，实际：%v", err)
	}

	closeOnceSafe(runtimeRelease)
	select {
	case runErr := <-h.done:
		h.exited = true
		if !errors.Is(runErr, errInjected) {
			t.Fatalf("desktop-service 必须返回原始 Serve 错误，实际：%v", runErr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("desktop-service 未退出")
	}
	waitForRuntimeLockReleased(t, h.stateDir)
}

// TestServeErrorWithNilUIServerDoesNotPanic 验证只读 HTTP 启动失败（uiServer=nil）
// 且 IPC Serve 异常退出时，收尾路径不会因 nil 解引用而 panic，且正常释放锁。
func TestServeErrorWithNilUIServerDoesNotPanic(t *testing.T) {
	var fl *faultyListener
	errInjected := errors.New("injected listener failure without ui")

	h := startServiceHarness(t, desktopServiceOptions{
		listenIPC: func(endpoint string, handlers desktop.Handlers) (*desktop.Server, error) {
			raw, err := desktop.Listen(endpoint)
			if err != nil {
				return nil, err
			}
			fl = &faultyListener{Listener: raw}
			return desktop.NewServerWithListener(endpoint, fl, handlers)
		},
		startUI: func(*tray.StateHub) (desktopUIServer, error) {
			return nil, errors.New("ui listen disabled in test")
		},
	})
	h.waitState(t, tray.ConnectionStateUnpaired)

	fl.injectError(errInjected)
	select {
	case runErr := <-h.done:
		h.exited = true
		if !errors.Is(runErr, errInjected) {
			t.Fatalf("必须返回 Serve 错误，实际：%v", runErr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("desktop-service 未退出")
	}
	waitForRuntimeLockReleased(t, h.stateDir)
}

// failFirstShutdownWriteListener 在首个含 shutdown 请求的连接写回响应时返回错误，
// 用来模拟「关机成功回复没有写到客户端」但服务端已停止接受新请求的场景。
type failFirstShutdownWriteListener struct {
	net.Listener
	writeErr     error
	failedWrites atomic.Int32
}

func (l *failFirstShutdownWriteListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &failFirstShutdownWriteConn{
		Conn:         conn,
		writeErr:     l.writeErr,
		failedWrites: &l.failedWrites,
	}, nil
}

type failFirstShutdownWriteConn struct {
	net.Conn
	writeErr     error
	failedWrites *atomic.Int32
	mu           sync.Mutex
	sawShutdown  bool
}

func (c *failFirstShutdownWriteConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if n > 0 && bytes.Contains(b[:n], []byte(desktop.CommandShutdown)) {
		c.mu.Lock()
		c.sawShutdown = true
		c.mu.Unlock()
	}
	return n, err
}

func (c *failFirstShutdownWriteConn) Write(b []byte) (int, error) {
	c.mu.Lock()
	armed := c.sawShutdown
	c.mu.Unlock()
	if armed {
		c.failedWrites.Add(1)
		return 0, c.writeErr
	}
	return c.Conn.Write(b)
}
