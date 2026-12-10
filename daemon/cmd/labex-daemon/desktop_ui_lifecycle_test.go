package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/dirlock"
	daemonsync "github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

func TestDesktopServiceUISyncCredentialAndTimeoutBusyMapping(t *testing.T) {
	// 1. 凭据库不可用时启动，/api/sync 如实返回 503 credential_store_unavailable。
	store, backend := useTestKeyringStore(t)
	backend.getErr = errTestKeyringLocked
	hErr := startServiceHarness(t, desktopServiceOptions{store: store})
	hErr.waitState(t, tray.ConnectionStateError)

	errURL := hErr.service.hub.Snapshot().DashboardURL
	errGrant, err := hErr.service.beginUIHostSession()
	if err != nil {
		t.Fatalf("beginUIHostSession(err): %v", err)
	}
	errOrigin, errCookie := uiExchangeCookie(t, errURL, errGrant)
	code, body := postUIAction(t, errURL+"api/sync", errOrigin, errCookie)
	if code != http.StatusServiceUnavailable || !strings.Contains(body, desktop.StatusErrorCredentialStore) {
		t.Fatalf("keyring error POST /api/sync got %d body=%s", code, body)
	}

	// 2. timeout 未完成 DropConnection/Detach 前，及断线 Detach 等待旧 apply 收尾期间，
	//    /api/sync 均必须返回 409 sync_busy，不得误报 device_offline 或放行新拉取。
	wss := newControllableSyncWSS(t)
	timedOutEntered := make(chan struct{})
	timedOutRelease := make(chan struct{})
	var timedOutOnce sync.Once
	applyEntered := make(chan struct{})
	applyRelease := make(chan struct{})
	var applyOnce sync.Once

	h := startServiceHarness(t, desktopServiceOptions{
		onService: func(s *desktopService) {
			s.restartChannelHook = func(_ context.Context, runtime *pairedRuntime) {
				timedOutOnce.Do(func() {
					close(timedOutEntered)
					<-timedOutRelease
				})
				runtime.channel.DropConnection()
			}
		},
	})
	t.Cleanup(func() {
		closeOnceSafe(timedOutRelease)
		closeOnceSafe(applyRelease)
	})
	h.waitState(t, tray.ConnectionStateUnpaired)
	workDir := newTestWorkspace(t)
	writeTestConfig(t, h.stateDir, []device.Binding{{ProjectID: 42, LocalPath: workDir}})
	saveTestCredentials(t, h.store, wss.srv.URL)
	h.waitStatus(t, device.StateConnected, true)

	h.service.mu.Lock()
	rt := h.service.runtime
	h.service.mu.Unlock()
	rt.syncClient.ResponseTimeout = 20 * time.Millisecond

	origObs := rt.syncClient.Observer
	rt.syncClient.Observer = daemonsync.LifecycleObserverFunc(func(event daemonsync.LifecycleEvent) {
		if origObs != nil {
			origObs.OnSyncEvent(event)
		}
		if event.Phase == daemonsync.PhaseApplying {
			applyOnce.Do(func() {
				close(applyEntered)
				<-applyRelease
			})
		}
	})

	urlStr := h.service.hub.Snapshot().DashboardURL
	grant, err := h.service.beginUIHostSession()
	if err != nil {
		t.Fatalf("beginUIHostSession: %v", err)
	}
	origin, cookie := uiExchangeCookie(t, urlStr, grant)

	// (a) 首次 pull 不回复 batch -> 触发真实 PhaseTimedOut，卡在 DropConnection 前的屏障上。
	if code, raw := postUIAction(t, urlStr+"api/sync", origin, cookie); code != http.StatusAccepted {
		t.Fatalf("initial sync got %d body=%s", code, raw)
	}
	awaitSignal(t, wss.pullSeen, "必须先收到 sync.pull")
	awaitSignal(t, timedOutEntered, "必须触发真实 PhaseTimedOut")
	snapAfterTimeout := h.service.hub.Snapshot()
	if !snapAfterTimeout.Syncing || len(snapAfterTimeout.RecentSyncs) == 0 || snapAfterTimeout.RecentSyncs[0].State != string(daemonsync.PhaseTimedOut) {
		t.Fatalf("timeout 必须立即产生失败投影且保持活动 busy：%+v", snapAfterTimeout)
	}

	busyCode, busyBody := postUIAction(t, urlStr+"api/sync", origin, cookie)
	if busyCode != http.StatusConflict || !strings.Contains(busyBody, `"sync_busy"`) {
		t.Fatalf("timeout 后未完成 Detach 前必须返回 409 sync_busy，实际 %d body=%s", busyCode, busyBody)
	}
	closeOnceSafe(timedOutRelease)

	// 必须先确认旧连接已通过 DropConnection 触发重连（第 2 次 auth.hello 完成），
	// 避免后续步骤误读到 DropConnection 调度前的旧 connected 状态。
	reconnectDeadline := time.Now().Add(5 * time.Second)
	for wss.hellos.Load() < 2 {
		if time.Now().After(reconnectDeadline) {
			t.Fatalf("timeout 放行 DropConnection 后必须完成重连，当前 hellos=%d", wss.hellos.Load())
		}
		time.Sleep(10 * time.Millisecond)
	}

	// 等待 DropConnection 完成 Detach 并重连成功。
	waitForSyncProjectionIdle(t, h.service.hub)
	h.waitStatus(t, device.StateConnected, true)
	// 第 (a) 步已验证超时与重连恢复；后续步骤恢复默认响应超时，避免高负载调度抖动误触发 20ms 断连。
	rt.syncClient.ResponseTimeout = daemonsync.Timeout

	// (b) 第二次 pull 后注入一个卡在 PhaseApplying 的在途批次处理，关闭 WS 连接触发 StateRetry 与 Detach：
	//     在 Detach 等待旧 apply 退出期间，尽管连接态已经是 retry，/api/sync 仍必须返回 409 sync_busy。
	if code, raw := postUIAction(t, urlStr+"api/sync", origin, cookie); code != http.StatusAccepted {
		t.Fatalf("second sync got %d body=%s", code, raw)
	}
	awaitSignal(t, wss.pullSeen, "第二次 sync 必须先发出 sync.pull")
	pkg := []byte(`{"workspaceId":"42","projectId":42,"changeSets":[],"changedFiles":[]}`)
	batchPayload, _ := json.Marshal(map[string]any{
		"workspace_id": "42",
		"batch_id":     "batch-detach-barrier",
		"channel":      "wss-single-frame",
		"payload":      base64.StdEncoding.EncodeToString(pkg),
	})
	handleDone := make(chan error, 1)
	go func() { handleDone <- rt.runner.Handle("sync.batch", batchPayload) }()
	select {
	case <-applyEntered:
	case handleErr := <-handleDone:
		t.Fatalf("sync.batch 未进入 PhaseApplying 屏障就提前退出：%v", handleErr)
	case <-time.After(5 * time.Second):
		t.Fatal("必须进入 PhaseApplying 屏障")
	}

	wss.closeActiveConn()
	h.waitStatus(t, device.StateRetry, true)

	detachBusyCode, detachBusyBody := postUIAction(t, urlStr+"api/sync", origin, cookie)
	if detachBusyCode != http.StatusConflict || !strings.Contains(detachBusyBody, `"sync_busy"`) {
		t.Fatalf("Detach 期间旧 apply 尚未退出时必须返回 409 sync_busy，实际 %d body=%s", detachBusyCode, detachBusyBody)
	}
	closeOnceSafe(applyRelease)
	<-handleDone
	waitForSyncProjectionIdle(t, h.service.hub)
	h.waitStatus(t, device.StateConnected, true)

	// (c) Detach 与重连完成后，允许下一次拉取。
	wss.setAutoBatch(true)
	retryCode, retryBody := postUIAction(t, urlStr+"api/sync", origin, cookie)
	if retryCode != http.StatusAccepted {
		t.Fatalf("重连恢复后应允许新 sync.pull，实际 %d body=%s", retryCode, retryBody)
	}
	awaitSignal(t, wss.appliedSeen, "恢复后拉取应正常完成")
}

func TestDesktopServiceUIShutdownReturnsFullResponseThenRunsG2CleanupOrder(t *testing.T) {
	deviceSrv := newTestDeviceServer(t, 0)
	httpEntered := make(chan struct{}, 1)
	httpRelease := make(chan struct{})
	runtimeEntered := make(chan struct{}, 1)
	runtimeRelease := make(chan struct{})

	h := startServiceHarness(t, desktopServiceOptions{
		startUIWithOptions: func(hub *tray.StateHub, uiOpts tray.UIServerOptions) (desktopUIServer, error) {
			realUI, err := tray.StartUIServerWithOptions(hub, uiOpts)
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
	grant, err := h.service.beginUIHostSession()
	if err != nil {
		t.Fatalf("beginUIHostSession: %v", err)
	}
	origin, cookie := uiExchangeCookie(t, dashboardURL, grant)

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

	// POST /api/shutdown 在途工作仍卡住时也必须收到完整 202 JSON 响应。
	statusCode, body := postUIAction(t, dashboardURL+"api/shutdown", origin, cookie)
	if statusCode != http.StatusAccepted || !strings.Contains(body, `"stopping":true`) {
		t.Fatalf("POST /api/shutdown got %d body=%s", statusCode, body)
	}
	if h.service.hub.AcceptingRequests() {
		t.Fatal("POST /api/shutdown 后必须同步停止接受新 UI 请求")
	}
	if h.service.trackWorkAllowed() {
		t.Fatal("POST /api/shutdown 后必须停止接受新同步工作")
	}
	if _, err := h.service.sessions.Authorize(cookie.Value, tray.CapabilitySync); !errors.Is(err, tray.ErrSessionRevoked) {
		t.Fatalf("shutdown 开始后 session 必须已撤销，实际：%v", err)
	}
	assertHTTPStatus503(t, dashboardURL+"api/status")
	assertIPCStatusOK(t, keepConn, "ui-shutdown-keep")
	assertDirAndRuntimeLocked(t, h.stateDir, "dev-service-1", workDir, "在途写盘未完成时")

	// 放行在途写盘 → HTTP Shutdown 屏障 → 放行 HTTP → 关 IPC → 放目录锁 → 放 runtime 锁。
	releaseWork()
	workReleased = true
	awaitSignal(t, httpEntered, "在途写盘结束后必须进入 HTTP Shutdown")
	assertDirAndRuntimeLocked(t, h.stateDir, "dev-service-1", workDir, "HTTP Shutdown 未完成时")

	closeOnceSafe(httpRelease)
	awaitSignal(t, runtimeEntered, "HTTP/IPC 关闭后必须释放目录锁并进入 runtime 解锁前钩子")
	assertHTTPClosed(t, dashboardURL+"api/status")
	assertIPCUnavailable(t, h.endpoint)

	if err := lockUnlock(h.stateDir, "dev-service-1", workDir); err != nil {
		t.Fatalf("HTTP/IPC 关闭后目录锁必须已释放：%v", err)
	}
	if _, err := dirlock.AcquireRuntime(h.stateDir); !errors.Is(err, dirlock.ErrRuntimeLocked) {
		t.Fatalf("runtime 锁必须最后释放，实际：%v", err)
	}

	closeOnceSafe(runtimeRelease)
	select {
	case runErr := <-h.done:
		h.exited = true
		if runErr != nil {
			t.Fatalf("POST /api/shutdown 退出不应报错：%v", runErr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("desktop-service 未退出")
	}
	waitForRuntimeLockReleased(t, h.stateDir)
}

func TestDesktopServiceIPCShutdownRevokesAllUISessionsAndBlocksActions(t *testing.T) {
	httpEntered := make(chan struct{}, 1)
	httpRelease := make(chan struct{})
	h := startServiceHarness(t, desktopServiceOptions{
		startUIWithOptions: func(hub *tray.StateHub, uiOpts tray.UIServerOptions) (desktopUIServer, error) {
			realUI, err := tray.StartUIServerWithOptions(hub, uiOpts)
			if err != nil {
				return nil, err
			}
			return &barrierUIServer{real: realUI, entered: httpEntered, release: httpRelease}, nil
		},
	})
	t.Cleanup(func() { closeOnceSafe(httpRelease) })

	h.waitState(t, tray.ConnectionStateUnpaired)
	dashboardURL := h.service.hub.Snapshot().DashboardURL
	grant, err := h.service.beginUIHostSession()
	if err != nil {
		t.Fatalf("beginUIHostSession: %v", err)
	}
	origin, cookie := uiExchangeCookie(t, dashboardURL, grant)

	if err := h.shutdownByIPC(); err != nil {
		t.Fatalf("shutdownByIPC: %v", err)
	}
	awaitSignal(t, httpEntered, "IPC Shutdown 必须进入 HTTP 关闭阶段")

	if _, err := h.service.sessions.Authorize(cookie.Value, tray.CapabilitySync); !errors.Is(err, tray.ErrSessionRevoked) {
		t.Fatalf("IPC shutdown 后 UI session 必须立即撤销，实际：%v", err)
	}
	if _, err := h.service.beginUIHostSession(); !errors.Is(err, desktop.ErrServiceStopping) {
		t.Fatalf("IPC shutdown 后不得再颁发 UI bootstrap，实际：%v", err)
	}
	syncCode, _ := postUIAction(t, dashboardURL+"api/sync", origin, cookie)
	stopCode, _ := postUIAction(t, dashboardURL+"api/shutdown", origin, cookie)
	if syncCode != http.StatusServiceUnavailable || stopCode != http.StatusServiceUnavailable {
		t.Fatalf("IPC shutdown 期间 HTTP 写动作必须返回 503，实际 sync=%d shutdown=%d", syncCode, stopCode)
	}

	closeOnceSafe(httpRelease)
	select {
	case runErr := <-h.done:
		h.exited = true
		if runErr != nil {
			t.Fatalf("IPC shutdown 退出错误：%v", runErr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("desktop-service 未退出")
	}
}
