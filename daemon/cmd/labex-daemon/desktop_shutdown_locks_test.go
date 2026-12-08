package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/dirlock"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

// controllableDeviceServer 支持向活动 WS 连接主动推送消息或发送不可恢复关闭帧。
type controllableDeviceServer struct {
	srv     *httptest.Server
	closed  chan struct{}
	writeMu sync.Mutex
	conn    *websocket.Conn
}

func newControllableDeviceServer(t *testing.T) *controllableDeviceServer {
	t.Helper()
	d := &controllableDeviceServer{closed: make(chan struct{}, 8)}
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	d.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		d.writeMu.Lock()
		d.conn = conn
		d.writeMu.Unlock()
		defer func() {
			d.writeMu.Lock()
			if d.conn == conn {
				d.conn = nil
			}
			d.writeMu.Unlock()
			_ = conn.Close()
		}()
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				select {
				case d.closed <- struct{}{}:
				default:
				}
				return
			}
			var env struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(raw, &env) != nil {
				continue
			}
			if env.Type == "auth.hello" {
				d.writeMu.Lock()
				_ = conn.WriteMessage(websocket.TextMessage, []byte(
					`{"id":"ack","type":"auth.hello_ack","payload":{"session_ticket":"tk-ctrl","session_ttl_ms":60000,"heartbeat_interval_ms":30000,"pending_counts":0}}`))
				d.writeMu.Unlock()
			}
		}
	}))
	t.Cleanup(d.srv.Close)
	return d
}

func (d *controllableDeviceServer) sendText(t *testing.T, msg string) {
	t.Helper()
	d.writeMu.Lock()
	defer d.writeMu.Unlock()
	if d.conn == nil {
		t.Fatal("WS 连接尚未建立")
	}
	if err := d.conn.WriteMessage(websocket.TextMessage, []byte(msg)); err != nil {
		t.Fatalf("发送 WS 文本帧失败：%v", err)
	}
}

func (d *controllableDeviceServer) sendClose(t *testing.T, code int, reason string) {
	t.Helper()
	d.writeMu.Lock()
	defer d.writeMu.Unlock()
	if d.conn == nil {
		t.Fatal("WS 连接尚未建立")
	}
	if err := d.conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(code, reason)); err != nil {
		t.Fatalf("发送 WS 关闭帧失败：%v", err)
	}
}

// TestFatalDuringShutdownKeepsWorkspaceLockUntilHTTPAndIPCClosed 验证关机时即使
// 后台 fatal 处理正在进行，在同步工作结束、HTTP 与 IPC 都关闭前，工作区锁仍不能被取得；
// HTTP/IPC 关闭后工作区锁可重新取得；daemon 完全退出后 runtime 锁才可重新取得。
func TestFatalDuringShutdownKeepsWorkspaceLockUntilHTTPAndIPCClosed(t *testing.T) {
	deviceSrv := newControllableDeviceServer(t)

	fatalEntered := make(chan struct{}, 1)
	fatalRelease := make(chan struct{})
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
		closeOnceSafe(fatalRelease)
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

	// 卡住一条在途 OpenWindow，用来卡住 IPC server.Wait()（HTTP 已关但 IPC 未关）。
	inFlightOpenDone := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		inFlightOpenDone <- h.client.OpenWindow(ctx)
	}()
	awaitSignal(t, openEntered, "在途 OpenWindow 未进入 barrier")

	// 登记在途同步写盘工作，并设置 fatal 回调 barrier。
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

	h.service.mu.Lock()
	h.service.beforeFatalHook = func() {
		select {
		case fatalEntered <- struct{}{}:
		default:
		}
		<-fatalRelease
	}
	h.service.mu.Unlock()

	// 由真实 WS 服务端下发吊销关闭帧触发后台 onChannelFatal，并卡在 barrier。
	deviceSrv.sendClose(t, device.CloseDeviceRevoked, "revoked during shutdown test")
	awaitSignal(t, fatalEntered, "fatal 回调未进入 barrier")

	if err := h.shutdownByIPC(); err != nil {
		t.Fatalf("IPC Shutdown: %v", err)
	}

	// fatal 仍在进行时：工作区锁与 runtime 锁不可取得，HTTP 已 503，IPC 仍可用。
	assertHTTPStatus503(t, dashboardURL+"api/status")
	assertIPCStatusOK(t, keepConn, "fatal-keep-1")
	assertDirAndRuntimeLocked(t, h.stateDir, "dev-service-1", workDir, "fatal 处理正在进行时")

	// 放行 fatal 回调，但仍有在途同步写盘：不得进入 HTTP 关闭，两把锁仍不可取得。
	closeOnceSafe(fatalRelease)
	select {
	case <-httpEntered:
		t.Fatal("在途同步工作未结束前不得进入 HTTP 关闭")
	case <-time.After(100 * time.Millisecond):
	}
	assertDirAndRuntimeLocked(t, h.stateDir, "dev-service-1", workDir, "fatal 完成后在途同步未结束时")

	// 放行在途同步工作：进入 HTTP 关闭，HTTP 尚未关闭前工作区锁仍不可取得。
	releaseWork()
	workReleased = true
	awaitSignal(t, httpEntered, "放行同步工作后必须进入 HTTP 关闭")
	assertDirAndRuntimeLocked(t, h.stateDir, "dev-service-1", workDir, "HTTP 尚未关闭完成时")

	// 放行 HTTP 关闭，但卡住 IPC server.Wait()：IPC 关闭完成前工作区锁仍不可取得。
	closeOnceSafe(httpRelease)
	_ = keepConn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := desktop.ReadFrame(keepConn); err == nil {
		t.Fatal("server.Close() 后既有 IPC 连接必须断开")
	}
	assertHTTPClosed(t, dashboardURL+"api/status")
	assertIPCUnavailable(t, h.endpoint)
	select {
	case <-runtimeEntered:
		t.Fatal("IPC Wait 未完成前不得释放工作区锁")
	default:
	}
	assertDirAndRuntimeLocked(t, h.stateDir, "dev-service-1", workDir, "HTTP 已关闭但 IPC 尚未关闭完成时")

	// 放行 IPC 在途连接：HTTP 与 IPC 均已关闭，工作区锁可取得，但 runtime 锁仍被持有。
	closeOnceSafe(openRelease)
	<-inFlightOpenDone
	awaitSignal(t, runtimeEntered, "HTTP/IPC 关闭后必须释放工作区锁并到达 runtime 解锁前钩子")
	if err := lockUnlock(h.stateDir, "dev-service-1", workDir); err != nil {
		t.Fatalf("HTTP/IPC 关闭后工作区锁必须可重新取得：%v", err)
	}
	if _, err := dirlock.AcquireRuntime(h.stateDir); !errors.Is(err, dirlock.ErrRuntimeLocked) {
		t.Fatalf("daemon 完全退出前 runtime 锁仍须保持持有，实际：%v", err)
	}

	// 放行 runtime 锁释放：daemon 完全退出后 runtime 锁可重新取得。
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

// TestFatalReconcileRaceDuringShutdownDoesNotReleaseLockEarly 验证 onChannelFatal
// 已经穿过 beforeFatalHook、正在 drainReconcile 等待对账时进入关机，
// 也不得在 HTTP/IPC 关闭前释放工作区锁。

func TestNormalUnpairReleasesWorkspaceLockAfterCleanup(t *testing.T) {
	deviceSrv := newControllableDeviceServer(t)
	h := startServiceHarness(t, desktopServiceOptions{})
	h.waitState(t, tray.ConnectionStateUnpaired)

	workDir := newTestWorkspace(t)
	writeTestConfig(t, h.stateDir, []device.Binding{{ProjectID: 42, LocalPath: workDir}})
	saveTestCredentials(t, h.store, deviceSrv.srv.URL)
	h.waitStatus(t, device.StateConnected, true)

	h.service.mu.Lock()
	rt := h.service.runtime
	h.service.mu.Unlock()
	if rt == nil || rt.runner == nil {
		t.Fatal("运行时与 runner 必须已建立")
	}

	syncEntered := make(chan struct{}, 1)
	syncRelease := make(chan struct{})
	t.Cleanup(func() { closeOnceSafe(syncRelease) })
	rt.runner.handleOverride = func(string, json.RawMessage) error {
		select {
		case syncEntered <- struct{}{}:
		default:
		}
		<-syncRelease
		return nil
	}

	// 先卡住一条同步消息，确保 unpair 的清理真正处于等待同步收尾中。
	deviceSrv.sendText(t, `{"id":"n-normal-1","type":"sync.notify","payload":{"workspace_id":"42"}}`)
	awaitSignal(t, syncEntered, "在途同步处理未进入 barrier")

	if err := h.store.Clear(); err != nil {
		t.Fatalf("清除凭据：%v", err)
	}
	awaitSignal(t, deviceSrv.closed, "正常 unpair 必须先关闭设备通道")

	// 清理未完成前，工作区锁不得释放。
	if err := lockUnlock(h.stateDir, "dev-service-1", workDir); err == nil {
		t.Fatal("正常 unpair 清理结束前工作区锁不得释放")
	}

	// 放行清理，状态回到 unpaired，工作区锁及时释放，而 service 与 runtime 锁保持在线。
	closeOnceSafe(syncRelease)
	status := h.waitStatus(t, tray.ConnectionStateUnpaired, false)
	if !status.PairedKnown {
		t.Fatal(fmt.Sprintf("正常 unpair 后 PairedKnown 必须为 true：%+v", status))
	}
	if senderAttached(rt) {
		t.Fatal("正常 unpair 清理结束后 Detach 必须已完成")
	}
	if err := lockUnlock(h.stateDir, "dev-service-1", workDir); err != nil {
		t.Fatalf("正常 unpair 清理结束后工作区锁必须及时释放：%v", err)
	}
	if _, err := dirlock.AcquireRuntime(h.stateDir); !errors.Is(err, dirlock.ErrRuntimeLocked) {
		t.Fatalf("正常 unpair 后 service 仍应持有 runtime 锁，实际：%v", err)
	}
}
