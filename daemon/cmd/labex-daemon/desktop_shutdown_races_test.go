package main

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/dirlock"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

func TestFatalReconcileRaceDuringShutdownDoesNotReleaseLockEarly(t *testing.T) {
	deviceSrv := newControllableDeviceServer(t)
	httpEntered := make(chan struct{}, 1)
	httpRelease := make(chan struct{})
	runtimeEntered := make(chan struct{}, 1)
	runtimeRelease := make(chan struct{})
	h := startServiceHarness(t, desktopServiceOptions{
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
	h.service.mu.Lock()
	rt := h.service.runtime
	h.service.mu.Unlock()
	if rt == nil {
		t.Fatal("运行时必须已建立")
	}
	rt.reconcileWg.Add(1)
	reconcileReleased := false
	defer func() {
		if !reconcileReleased {
			rt.reconcileWg.Done()
		}
	}()
	deviceSrv.sendClose(t, device.CloseDeviceRevoked, "revoked during reconcile")
	select {
	case <-rt.runCtx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("onChannelFatal 未进入 drainReconcile")
	}
	if err := h.shutdownByIPC(); err != nil {
		t.Fatalf("IPC Shutdown: %v", err)
	}
	rt.reconcileWg.Done()
	reconcileReleased = true
	awaitSignal(t, httpEntered, "放行对账后必须进入 HTTP 关闭")
	assertDirAndRuntimeLocked(t, h.stateDir, "dev-service-1", workDir, "fatal 对账收尾碰上关机、HTTP 尚未关闭时")
	closeOnceSafe(httpRelease)
	awaitSignal(t, runtimeEntered, "HTTP/IPC 关闭后必须到达 runtime 解锁前钩子")
	if err := lockUnlock(h.stateDir, "dev-service-1", workDir); err != nil {
		t.Fatalf("HTTP/IPC 关闭后工作区锁必须已释放：%v", err)
	}
	if _, err := dirlock.AcquireRuntime(h.stateDir); !errors.Is(err, dirlock.ErrRuntimeLocked) {
		t.Fatalf("daemon 完全退出前 runtime 锁不得释放，实际：%v", err)
	}
	closeOnceSafe(runtimeRelease)
	select {
	case err := <-h.done:
		h.exited = true
		if err != nil {
			t.Fatalf("desktop-service 退出错误：%v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("desktop-service 未退出")
	}
	waitForRuntimeLockReleased(t, h.stateDir)
}

// TestUnpairDuringShutdownKeepsWorkspaceLockUntilHTTPAndIPCClosed 验证关机时即使
// 取消配对正在清理，在同步工作结束、HTTP 与 IPC 都关闭前也不能释放工作区锁。
func TestUnpairDuringShutdownKeepsWorkspaceLockUntilHTTPAndIPCClosed(t *testing.T) {
	deviceSrv := newControllableDeviceServer(t)
	syncEntered := make(chan struct{}, 1)
	syncRelease := make(chan struct{})
	openEntered := make(chan struct{}, 1)
	openRelease := make(chan struct{})
	httpEntered := make(chan struct{}, 1)
	httpRelease := make(chan struct{})
	runtimeEntered := make(chan struct{}, 1)
	runtimeRelease := make(chan struct{})
	h := startServiceHarness(t, desktopServiceOptions{
		openWindow: func() error {
			select {
			case openEntered <- struct{}{}:
			default:
			}
			<-openRelease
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
		closeOnceSafe(syncRelease)
		closeOnceSafe(openRelease)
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
	inFlightOpenDone := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		inFlightOpenDone <- h.client.OpenWindow(ctx)
	}()
	awaitSignal(t, openEntered, "在途 OpenWindow 未进入 barrier")
	h.service.mu.Lock()
	rt := h.service.runtime
	h.service.mu.Unlock()
	if rt == nil || rt.runner == nil {
		t.Fatal("运行时与 runner 必须已建立")
	}
	rt.runner.handleOverride = func(string, json.RawMessage) error {
		select {
		case syncEntered <- struct{}{}:
		default:
		}
		<-syncRelease
		return nil
	}
	deviceSrv.sendText(t, `{"id":"n-1","type":"sync.notify","payload":{"workspace_id":"42"}}`)
	awaitSignal(t, syncEntered, "在途同步处理未进入 barrier")
	if err := h.store.Clear(); err != nil {
		t.Fatalf("清除凭据：%v", err)
	}
	awaitSignal(t, deviceSrv.closed, "unpair 必须先关闭设备通道再等待同步收尾")
	if err := h.shutdownByIPC(); err != nil {
		t.Fatalf("IPC Shutdown: %v", err)
	}
	assertHTTPStatus503(t, dashboardURL+"api/status")
	assertIPCStatusOK(t, keepConn, "unpair-keep-1")
	assertDirAndRuntimeLocked(t, h.stateDir, "dev-service-1", workDir, "取消配对正在等待同步结束时")
	closeOnceSafe(syncRelease)
	awaitSignal(t, httpEntered, "同步与取消配对收尾完成后必须进入 HTTP 关闭")
	assertDirAndRuntimeLocked(t, h.stateDir, "dev-service-1", workDir, "取消配对已收尾但 HTTP 尚未关闭时")
	closeOnceSafe(httpRelease)
	_ = keepConn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := desktop.ReadFrame(keepConn); err == nil {
		t.Fatal("server.Close() 后既有 IPC 连接必须断开")
	}
	assertHTTPClosed(t, dashboardURL+"api/status")
	assertIPCUnavailable(t, h.endpoint)
	select {
	case <-runtimeEntered:
		t.Fatal("IPC 关闭完成前不得释放工作区锁")
	default:
	}
	assertDirAndRuntimeLocked(t, h.stateDir, "dev-service-1", workDir, "HTTP 已关闭但 IPC 尚未关闭完成时")
	closeOnceSafe(openRelease)
	<-inFlightOpenDone
	awaitSignal(t, runtimeEntered, "HTTP/IPC 关闭后必须释放工作区锁并到达 runtime 解锁前钩子")
	if err := lockUnlock(h.stateDir, "dev-service-1", workDir); err != nil {
		t.Fatalf("HTTP/IPC 关闭后工作区锁必须可重新取得：%v", err)
	}
	if _, err := dirlock.AcquireRuntime(h.stateDir); !errors.Is(err, dirlock.ErrRuntimeLocked) {
		t.Fatalf("daemon 完全退出前 runtime 锁仍须保持持有，实际：%v", err)
	}
	closeOnceSafe(runtimeRelease)
	select {
	case err := <-h.done:
		h.exited = true
		if err != nil {
			t.Fatalf("desktop-service 退出错误：%v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("desktop-service 未退出")
	}
	waitForRuntimeLockReleased(t, h.stateDir)
}

// TestUnpairReadRacingShutdownDoesNotReleaseLockEarly 验证 supervisor 读凭据期间
// 发生 unpair 并与关机并发时，不会在 HTTP/IPC 关闭前释放工作区锁。
func TestUnpairReadRacingShutdownDoesNotReleaseLockEarly(t *testing.T) {
	cfgRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)
	deviceSrv := newTestDeviceServer(t, 0)
	store, _ := useTestKeyringStore(t)
	proxy := &blockingStore{blockOnce: true}
	httpEntered := make(chan struct{}, 1)
	httpRelease := make(chan struct{})
	runtimeEntered := make(chan struct{}, 1)
	runtimeRelease := make(chan struct{})
	var svc *desktopService
	opts := desktopServiceOptions{
		store:    store,
		interval: 20 * time.Millisecond,
		onService: func(s *desktopService) {
			svc = s
			s.loadCredentials = func() (device.Credentials, error) {
				return proxy.load(store)
			}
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
	}
	t.Cleanup(func() {
		closeOnceSafe(httpRelease)
		closeOnceSafe(runtimeRelease)
	})
	stateDir := device.DefaultStateDir()
	endpoint := desktop.Endpoint(stateDir)
	client := desktop.NewClient(endpoint)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- runDesktopServiceWithOptions(ctx, nil, opts) }()
	waitForService(t, client)
	workDir := newTestWorkspace(t)
	writeTestConfig(t, stateDir, []device.Binding{{ProjectID: 42, LocalPath: workDir}})
	saveTestCredentials(t, store, deviceSrv.srv.URL)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st, err := client.ServiceStatus(context.Background())
		if err == nil && st.ConnectionState == device.StateConnected && st.Paired {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if svc == nil {
		t.Fatal("service 必须已创建")
	}
	gate := make(chan struct{})
	entered := make(chan struct{}, 1)
	proxy.arm(gate, entered)
	awaitSignal(t, entered, "supervisor 未进入被卡住的凭据读取")
	if err := store.Clear(); err != nil {
		t.Fatalf("清除凭据：%v", err)
	}
	if err := client.Shutdown(context.Background()); err != nil {
		t.Fatalf("IPC Shutdown: %v", err)
	}
	close(gate)
	awaitSignal(t, httpEntered, "读到 ErrNoCredentials 后必须按序进入 HTTP 关闭")
	assertDirAndRuntimeLocked(t, stateDir, "dev-service-1", workDir, "停机时 dropToUnpaired 在 HTTP 关闭前")
	closeOnceSafe(httpRelease)
	awaitSignal(t, runtimeEntered, "HTTP/IPC 关闭后必须到达 runtime 解锁前钩子")
	if err := lockUnlock(stateDir, "dev-service-1", workDir); err != nil {
		t.Fatalf("HTTP/IPC 关闭后工作区锁必须已释放：%v", err)
	}
	if _, err := dirlock.AcquireRuntime(stateDir); !errors.Is(err, dirlock.ErrRuntimeLocked) {
		t.Fatalf("daemon 完全退出前 runtime 锁不得释放，实际：%v", err)
	}
	closeOnceSafe(runtimeRelease)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("desktop-service 退出错误：%v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("desktop-service 未退出")
	}
	waitForRuntimeLockReleased(t, stateDir)
}
