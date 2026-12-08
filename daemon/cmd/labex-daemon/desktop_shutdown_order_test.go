package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/dirlock"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

// barrierUIServer 包装真实 tray.UIServer，在 Shutdown 真正关闭 HTTP 之前
// 停在测试可控的 channel barrier 上。
type barrierUIServer struct {
	real    *tray.UIServer
	entered chan struct{}
	release chan struct{}
}

func (b *barrierUIServer) URL() string { return b.real.URL() }

func (b *barrierUIServer) Shutdown(ctx context.Context) error {
	select {
	case b.entered <- struct{}{}:
	default:
	}
	<-b.release
	return b.real.Shutdown(ctx)
}

// TestShutdownOrderKeepsLocksUntilCleanupCompletes 用多阶段 channel barrier
// 确定性证明 §5.1 的完整退出顺序：
// IPC Shutdown 写回完整响应 → 同步拒绝新同步/新 OpenWindow/HTTP(503) →
// 在途同步写盘收尾 → HTTP 关闭完成 → IPC 关闭完成（含在途连接退出）→
// 释放 workspace 目录锁 → 最后释放 daemon runtime 锁。
func TestShutdownOrderKeepsLocksUntilCleanupCompletes(t *testing.T) {
	deviceSrv := newTestDeviceServer(t, 0)

	var openCalls atomic.Int32
	openEntered := make(chan struct{}, 1)
	openRelease := make(chan struct{})
	httpEntered := make(chan struct{}, 1)
	httpRelease := make(chan struct{})
	runtimeEntered := make(chan struct{}, 1)
	runtimeRelease := make(chan struct{})

	h := startServiceHarness(t, desktopServiceOptions{
		openWindow: func() error {
			if openCalls.Add(1) == 1 {
				select {
				case openEntered <- struct{}{}:
				default:
				}
				<-openRelease
			}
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
	if dashboardURL == "" {
		t.Fatal("只读状态页必须已启动")
	}

	// 1. 先保留一条既有 IPC 连接，后续用它证明：
	//    (a) cleanup 期间 server 后台不会提前切断既有连接；
	//    (b) uiServer.Shutdown 完成后主循环才会执行 server.Close() 断开该连接。
	keepConn, err := desktop.Dial(context.Background(), h.endpoint)
	if err != nil {
		t.Fatalf("Dial(keepConn): %v", err)
	}
	defer func() { _ = keepConn.Close() }()

	// 2. 启动一条在途 OpenWindow（在 shutdown 之前进入），用于卡住 server.Wait()。
	inFlightOpenDone := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		inFlightOpenDone <- h.client.OpenWindow(ctx)
	}()
	awaitSignal(t, openEntered, "在途 OpenWindow 未进入 barrier")

	// 3. 登记一段卡住的在途同步写盘工作，占住 workWg；并接入新同步计数器验证拒绝。
	h.service.mu.Lock()
	rt := h.service.runtime
	h.service.mu.Unlock()
	if rt == nil || rt.runner == nil {
		t.Fatal("运行时与 runner 必须已建立")
	}
	var newSyncCalls atomic.Int32
	rt.runner.handleOverride = func(string, json.RawMessage) error {
		newSyncCalls.Add(1)
		return nil
	}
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

	// 4. 通过真实 IPC Shutdown 触发服务退出：客户端必须立即收到完整成功响应。
	if err := h.shutdownByIPC(); err != nil {
		t.Fatalf("IPC Shutdown 响应不得被截断：%v", err)
	}

	// === Barrier 1（在途写盘未放行）===
	// 响应返回后立刻确定性断言：新同步已拒绝、HTTP 返回 503、IPC 未提前关闭、
	// 新 OpenWindow 不启动任何工作、目录锁与 runtime 锁均仍被持有。
	if h.service.trackWorkAllowed() {
		t.Fatal("Shutdown 响应返回时不得再接受新的同步工作")
	}
	if _, ok := h.service.trackWork(); ok {
		t.Fatal("Shutdown 后 trackWork 必须拒绝登记")
	}
	if err := rt.runner.Handle("sync.notify", json.RawMessage(`{"workspace_id":"42"}`)); !errors.Is(err, errServiceStopping) {
		t.Fatalf("Shutdown 后 runner.Handle 必须拒绝新同步并返回 errServiceStopping，实际：%v", err)
	}
	if got := newSyncCalls.Load(); got != 0 {
		t.Fatalf("Shutdown 后不得执行新同步，实际执行 %d 次", got)
	}
	assertHTTPStatus503(t, dashboardURL+"api/status")
	assertHTTPStatus503(t, dashboardURL)

	if _, err := h.client.ServiceStatus(context.Background()); err != nil {
		t.Fatalf("在途写盘未完成时，IPC listener 不得提前关闭：%v", err)
	}
	assertIPCStatusOK(t, keepConn, "keep-alive-1")

	openErr := h.client.OpenWindow(context.Background())
	if !errors.Is(openErr, desktop.ErrServiceStopping) {
		t.Fatalf("cleanup 期间新 OpenWindow 必须返回 ErrServiceStopping，实际：%v", openErr)
	}
	if got := openCalls.Load(); got != 1 {
		t.Fatalf("cleanup 期间不得启动新的 OpenWindow 工作，实际调用次数 %d", got)
	}
	select {
	case <-httpEntered:
		t.Fatal("在途写盘未完成前不得进入 HTTP 关闭阶段")
	default:
	}
	assertDirAndRuntimeLocked(t, h.stateDir, "dev-service-1", workDir, "在途写盘未完成时")

	// === Barrier 2（放行在途写盘，卡在 HTTP 关闭完成前）===
	releaseWork()
	workReleased = true
	awaitSignal(t, httpEntered, "放行在途写盘后必须进入 HTTP 关闭")
	assertDirAndRuntimeLocked(t, h.stateDir, "dev-service-1", workDir, "HTTP 尚未关闭完成时")

	// === Barrier 3（放行 HTTP 关闭，卡在 IPC 在途连接退出前）===
	closeOnceSafe(httpRelease)
	// 一旦真实 uiServer.Shutdown 返回，主循环紧接着调 server.Close() 关闭 keepConn；
	// 用 keepConn 被服务端关闭作为「HTTP 已关闭、IPC 正在 Close/Wait」的确定性证据。
	_ = keepConn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := desktop.ReadFrame(keepConn); err == nil {
		t.Fatal("server.Close() 后既有 IPC 连接必须断开")
	}
	// 此时 HTTP 已不可连接，IPC 新拨号也已报 unavailable，但 server.Wait() 仍卡在 openRelease。
	assertHTTPClosed(t, dashboardURL+"api/status")
	assertIPCUnavailable(t, h.endpoint)
	select {
	case <-runtimeEntered:
		t.Fatal("IPC Wait 未完成前不得释放目录锁并进入 runtime 解锁前钩子")
	default:
	}
	assertDirAndRuntimeLocked(t, h.stateDir, "dev-service-1", workDir, "IPC 在途连接未收尾时")

	// === Barrier 4（放行 IPC 在途请求，卡在目录锁已释放、runtime 锁释放前）===
	closeOnceSafe(openRelease)
	<-inFlightOpenDone
	awaitSignal(t, runtimeEntered, "IPC 关闭完成后必须释放目录锁并到达 runtime 解锁前钩子")

	if err := lockUnlock(h.stateDir, "dev-service-1", workDir); err != nil {
		t.Fatalf("HTTP/IPC 关闭完成后目录锁必须已释放：%v", err)
	}
	if _, err := dirlock.AcquireRuntime(h.stateDir); !errors.Is(err, dirlock.ErrRuntimeLocked) {
		t.Fatalf("目录锁释放时 runtime 锁仍必须保持持有直到最后，实际：%v", err)
	}

	// === Barrier 5（放行 runtime 锁释放）===
	closeOnceSafe(runtimeRelease)
	select {
	case err := <-h.done:
		h.exited = true
		if err != nil {
			t.Fatalf("desktop-service 退出错误：%v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("放行后 desktop-service 未退出")
	}
	waitForRuntimeLockReleased(t, h.stateDir)
}

// TestIPCShutdownResponseIsNotTruncated 验证在空服务（瞬间完成排空）连续多轮
// 场景下，Shutdown 成功响应也完整写回客户端，不会被立刻执行的 Close 截断。
func TestIPCShutdownResponseIsNotTruncated(t *testing.T) {
	for round := 0; round < 10; round++ {
		h := startServiceHarness(t, desktopServiceOptions{})
		h.waitState(t, tray.ConnectionStateUnpaired)

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := h.client.Shutdown(ctx)
		cancel()
		if err != nil {
			t.Fatalf("第 %d 轮 Shutdown 必须收到完整成功响应：%v", round, err)
		}

		select {
		case err := <-h.done:
			h.exited = true
			if err != nil {
				t.Fatalf("第 %d 轮 desktop-service 退出错误：%v", round, err)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("第 %d 轮 Shutdown 后 desktop-service 未退出", round)
		}
	}
}

// TestStatusHubRejectsRequestsOnlyDuringCleanup 验证只读 UI 只在 cleanup
// 期间拒绝新请求，正常运行期间仍可读取。
func TestStatusHubRejectsRequestsOnlyDuringCleanup(t *testing.T) {
	h := startServiceHarness(t, desktopServiceOptions{})
	h.waitState(t, tray.ConnectionStateUnpaired)

	h.service.mu.Lock()
	hub := h.service.hub
	h.service.mu.Unlock()

	if !hub.AcceptingRequests() {
		t.Fatal("正常运行期间只读 UI 必须接受请求")
	}

	dashboardURL := hub.Snapshot().DashboardURL
	resp, err := http.Get(dashboardURL + "api/status")
	if err != nil {
		t.Fatalf("正常运行期间必须能读取状态页：%v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("正常期间状态页必须返回 200，实际 %d", resp.StatusCode)
	}

	hub.SetAcceptingRequests(false)
	assertHTTPStatus503(t, dashboardURL+"api/status")
	assertHTTPStatus503(t, dashboardURL)
}

func assertHTTPStatus503(t *testing.T, rawURL string) {
	t.Helper()
	resp, err := http.Get(rawURL)
	if err != nil {
		t.Fatalf("cleanup 期间 HTTP(%s) 不得提前关闭：%v", rawURL, err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("cleanup 期间 HTTP(%s) 必须返回 503，实际 %d", rawURL, resp.StatusCode)
	}
}

func assertHTTPClosed(t *testing.T, rawURL string) {
	t.Helper()
	resp, err := http.Get(rawURL)
	if err == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		t.Fatalf("HTTP 关闭后请求(%s) 不应仍被服务，状态码 %d", rawURL, resp.StatusCode)
	}
}

func assertIPCUnavailable(t *testing.T, endpoint string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	_, err := desktop.Dial(ctx, endpoint)
	if !errors.Is(err, desktop.ErrServiceUnavailable) {
		t.Fatalf("IPC 关闭后 Dial 必须返回 ErrServiceUnavailable，实际：%v", err)
	}
}

func assertIPCStatusOK(t *testing.T, conn net.Conn, id string) {
	t.Helper()
	if err := desktop.WriteFrame(conn, desktop.Envelope{
		Version: desktop.ProtocolVersion, ID: id, Command: desktop.CommandServiceStatus,
	}); err != nil {
		t.Fatalf("既有连接写状态请求失败：%v", err)
	}
	resp, err := desktop.ReadFrame(conn)
	if err != nil || resp.Error != nil {
		t.Fatalf("既有连接在 cleanup 期间必须可读：resp=%+v err=%v", resp, err)
	}
}

func assertDirAndRuntimeLocked(t *testing.T, stateDir, deviceID, workDir, stage string) {
	t.Helper()
	if err := lockUnlock(stateDir, deviceID, workDir); err == nil {
		t.Fatalf("%s，目录锁不得释放", stage)
	}
	if _, err := dirlock.AcquireRuntime(stateDir); !errors.Is(err, dirlock.ErrRuntimeLocked) {
		t.Fatalf("%s，runtime 锁不得释放，实际：%v", stage, err)
	}
}

func awaitSignal(t *testing.T, ch <-chan struct{}, msg string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal(msg)
	}
}

func closeOnceSafe(ch chan struct{}) {
	select {
	case <-ch:
	default:
		close(ch)
	}
}
