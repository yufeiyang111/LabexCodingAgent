package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/dirlock"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

// TestDesktopServiceShutdownWriteFailureStillCompletesOrderedShutdown 验证当 IPC
// Shutdown 响应未能写回客户端时：客户端不误判为成功，且 service 不会卡在
// 「拒绝新请求、却不退出」的中间态，仍完整执行排空、关 HTTP/IPC、放锁退出。
func TestDesktopServiceShutdownWriteFailureStillCompletesOrderedShutdown(t *testing.T) {
	deviceSrv := newTestDeviceServer(t, 0)

	var fl *failFirstShutdownWriteListener
	httpEntered := make(chan struct{}, 1)
	httpRelease := make(chan struct{})
	runtimeEntered := make(chan struct{}, 1)
	runtimeRelease := make(chan struct{})

	h := startServiceHarness(t, desktopServiceOptions{
		listenIPC: func(endpoint string, handlers desktop.Handlers) (*desktop.Server, error) {
			raw, err := desktop.Listen(endpoint)
			if err != nil {
				return nil, err
			}
			fl = &failFirstShutdownWriteListener{
				Listener: raw,
				writeErr: errors.New("injected shutdown write failure"),
			}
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

	// 客户端发 Shutdown，因写回失败不得当成成功回复。
	if err := h.shutdownByIPC(); err == nil {
		t.Fatal("关机响应未写回客户端时，客户端不得报告成功")
	}
	if fl.failedWrites.Load() == 0 {
		t.Fatal("测试必须命中 Shutdown 响应写回失败路径")
	}

	// 即使写回失败，StopAccepting 已生效且不能卡在拒收状态，必须进入有序关机流程。
	awaitSignal(t, httpEntered, "写回失败后服务仍必须进入有序关机（HTTP 关闭阶段）")
	assertHTTPStatus503(t, dashboardURL+"api/status")
	if err := h.client.OpenWindow(context.Background()); !errors.Is(err, desktop.ErrServiceStopping) {
		t.Fatalf("关机过程中 OpenWindow 必须返回 ErrServiceStopping，实际：%v", err)
	}
	assertDirAndRuntimeLocked(t, h.stateDir, "dev-service-1", workDir, "写回失败进入关机且 HTTP 未关闭前")

	closeOnceSafe(httpRelease)
	awaitSignal(t, runtimeEntered, "HTTP/IPC 关闭后必须到达 runtime 解锁前钩子")
	if err := lockUnlock(h.stateDir, "dev-service-1", workDir); err != nil {
		t.Fatalf("HTTP/IPC 关闭后工作区锁必须已释放：%v", err)
	}
	if _, err := dirlock.AcquireRuntime(h.stateDir); !errors.Is(err, dirlock.ErrRuntimeLocked) {
		t.Fatalf("daemon 未完全退出前 runtime 锁不得释放，实际：%v", err)
	}

	closeOnceSafe(runtimeRelease)
	select {
	case runErr := <-h.done:
		h.exited = true
		if runErr != nil {
			t.Fatalf("desktop-service 退出错误：%v", runErr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("desktop-service 未在写回失败后完成退出")
	}
	waitForRuntimeLockReleased(t, h.stateDir)
}
