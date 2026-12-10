package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

// closeCodeServer 握手成功后用指定关闭码断开，并统计握手次数。
//
// helloGate 非 nil 时在握手脚本与关闭帧之间等待，供测试插入并发写入。
func closeCodeServer(t *testing.T, code int, helloGate <-chan struct{}) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hellos atomic.Int32
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
		hellos.Add(1)
		_ = conn.WriteMessage(websocket.TextMessage, []byte(
			`{"id":"ack","type":"auth.hello_ack","payload":{"session_ticket":"tk","session_ttl_ms":60000,"heartbeat_interval_ms":30000,"pending_counts":0}}`))
		if helloGate != nil {
			<-helloGate
		}
		_ = conn.WriteMessage(websocket.CloseMessage,
			websocket.FormatCloseMessage(code, "terminal in test"))
	}))
	t.Cleanup(srv.Close)
	return srv, &hellos
}

// TestRevokedIsTerminalAndClearsOnlyRevokedCredentials 验证 revoked 只握手一次，
// 被吊销的凭据被清除，且后续 supervisor 轮询不再用同一份凭据握手。
func TestRevokedIsTerminalAndClearsOnlyRevokedCredentials(t *testing.T) {
	deviceSrv, hellos := closeCodeServer(t, device.CloseDeviceRevoked, nil)
	h := startServiceHarness(t, desktopServiceOptions{})
	h.waitState(t, tray.ConnectionStateUnpaired)

	workDir := newTestWorkspace(t)
	writeTestConfig(t, h.stateDir, []device.Binding{{ProjectID: 42, LocalPath: workDir}})
	saveTestCredentials(t, h.store, deviceSrv.URL)

	status := h.waitState(t, tray.ConnectionStateError)
	if status.ErrorCode != desktop.StatusErrorRevoked {
		t.Fatalf("错误码必须是 %q，实际 %q", desktop.StatusErrorRevoked, status.ErrorCode)
	}

	// 等几个 supervisor 周期，确认不会因同一份凭据再次握手。
	time.Sleep(h.service.interval * 5)
	if got := hellos.Load(); got != 1 {
		t.Fatalf("revoked 后不得用同一份凭据再次握手，实际 %d 次", got)
	}

	// 清除发生在 fatal 回调里：等待被吊销的旧凭据从存储中删除后再断言，
	// 期间 service 仍保持 revoked 终态直到重新配对。
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		exists, err := h.store.Exists()
		if err != nil {
			t.Fatalf("检查凭据是否存在：%v", err)
		}
		if !exists {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if exists, _ := h.store.Exists(); exists {
		t.Fatal("revoked 后凭据必须被清除")
	}
	if err := lockUnlock(h.stateDir, "dev-service-1", workDir); err != nil {
		t.Fatalf("revoked 后目录锁必须释放：%v", err)
	}
}

// TestProtocolMismatchIsTerminalAndKeepsCredentials 验证 protocol 是终态，
// 保留凭据，且不会因后续轮询再次握手。
func TestProtocolMismatchIsTerminalAndKeepsCredentials(t *testing.T) {
	deviceSrv, hellos := closeCodeServer(t, device.CloseProtocolOutOfRange, nil)
	h := startServiceHarness(t, desktopServiceOptions{})
	h.waitState(t, tray.ConnectionStateUnpaired)

	workDir := newTestWorkspace(t)
	writeTestConfig(t, h.stateDir, []device.Binding{{ProjectID: 42, LocalPath: workDir}})
	saveTestCredentials(t, h.store, deviceSrv.URL)

	status := h.waitState(t, tray.ConnectionStateError)
	if status.ErrorCode != desktop.StatusErrorProtocol {
		t.Fatalf("错误码必须是 %q，实际 %q", desktop.StatusErrorProtocol, status.ErrorCode)
	}
	if !status.Paired {
		t.Fatal("protocol 终态不得清除凭据，Paired 必须保持 true")
	}

	time.Sleep(h.service.interval * 5)
	if got := hellos.Load(); got != 1 {
		t.Fatalf("protocol 后不得用同一份凭据再次握手，实际 %d 次", got)
	}

	exists, err := h.store.Exists()
	if err != nil {
		t.Fatalf("检查凭据是否存在：%v", err)
	}
	if !exists {
		t.Fatal("protocol 终态必须保留凭据（升级后重启才能重试）")
	}
}

// TestFatalDoesNotDeleteNewCredentialsWrittenConcurrently 验证旧 Channel 的
// fatal 回调不会删除 CLI 并发写入的新凭据。
func TestFatalDoesNotDeleteNewCredentialsWrittenConcurrently(t *testing.T) {
	gate := make(chan struct{})
	deviceSrv, _ := closeCodeServer(t, device.CloseDeviceRevoked, gate)
	h := startServiceHarness(t, desktopServiceOptions{})
	h.waitState(t, tray.ConnectionStateUnpaired)

	workDir := newTestWorkspace(t)
	writeTestConfig(t, h.stateDir, []device.Binding{{ProjectID: 42, LocalPath: workDir}})
	saveTestCredentials(t, h.store, deviceSrv.URL)

	// 等旧连接完成握手（服务端此时卡在 helloGate）。
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if h.status(t).ConnectionState == device.StateConnected {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	// CLI 重新配对：写入新的设备身份。
	const newDeviceID = "dev-service-new"
	if err := h.store.Save(device.Credentials{
		DeviceID:     newDeviceID,
		RefreshToken: "tok-new-never-delete",
		ServerURL:    deviceSrv.URL,
		DeviceName:   "SERVICE-PC-NEW",
	}); err != nil {
		t.Fatalf("写入新凭据：%v", err)
	}

	// 放行旧连接：它以吊销码关闭，旧 fatal 回调随之到来。
	close(gate)

	deadline = time.Now().Add(5 * time.Second)
	var lastErr error
	var lastID string
	ok := false
	for time.Now().Before(deadline) {
		credentials, err := h.store.Load()
		switch {
		case err == nil && credentials.DeviceID == newDeviceID && credentials.RefreshToken == "tok-new-never-delete":
			ok = true
		case err == nil:
			lastID = credentials.DeviceID
		case !errors.Is(err, device.ErrNoCredentials):
			lastErr = err
		}
		if ok {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !ok {
		t.Fatalf("旧 fatal 回调删除了并发写入的新凭据：lastID=%q lastErr=%v", lastID, lastErr)
	}

	// 让 service 完整退出，避免测试目录在 Windows 上仍被凭据库锁句柄占用。
	if err := h.shutdownByIPC(); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	select {
	case err := <-h.done:
		h.exited = true
		if err != nil {
			t.Fatalf("desktop-service 退出错误：%v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("desktop-service 未退出")
	}

	// 等 supervisor 真正结束：它可能刚写完锁文件，Windows 上目录清理会因此失败。
	select {
	case <-h.service.superviseDone:
	case <-time.After(5 * time.Second):
		t.Fatal("supervisor 未结束")
	}
}

// TestFatalProjectsTerminalStateToReadOnlyProjection 验证 revoked 与 protocol
// 都会把终态投影到只读状态来源，页面不会继续显示旧的 connected。
func TestFatalProjectsTerminalStateToReadOnlyProjection(t *testing.T) {
	cases := []struct {
		name     string
		code     int
		wantCode string
		wantWord string
	}{
		{"revoked", device.CloseDeviceRevoked, desktop.StatusErrorRevoked, "吊销"},
		{"protocol", device.CloseProtocolOutOfRange, desktop.StatusErrorProtocol, "协议"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			deviceSrv, _ := closeCodeServer(t, tc.code, nil)
			h := startServiceHarness(t, desktopServiceOptions{})
			h.waitState(t, tray.ConnectionStateUnpaired)

			workDir := newTestWorkspace(t)
			writeTestConfig(t, h.stateDir, []device.Binding{{ProjectID: 42, LocalPath: workDir}})
			saveTestCredentials(t, h.store, deviceSrv.URL)

			status := h.waitState(t, tray.ConnectionStateError)
			if status.ErrorCode != tc.wantCode {
				t.Fatalf("错误码必须是 %q，实际 %q", tc.wantCode, status.ErrorCode)
			}
			if !strings.Contains(status.ErrorMessage, tc.wantWord) {
				t.Fatalf("错误文案必须包含 %q，实际 %q", tc.wantWord, status.ErrorMessage)
			}
			if status.ConnectionState == device.StateConnected {
				t.Fatal("fatal 后不得继续投影成 connected")
			}

			// 只读页面必须看到同一终态，而不是旧的 connected。
			// revoked 会先投影 error、凭据清除后再推进到 unpaired；
			// 两者都是稳定终态，只要不再是 connected/connecting 即可。
			deadline := time.Now().Add(5 * time.Second)
			var snap tray.Snapshot
			for time.Now().Before(deadline) {
				snap = h.service.hub.Snapshot()
				if snap.ConnectionState != device.StateConnected &&
					snap.ConnectionState != tray.ConnectionStateConnecting {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			if snap.ConnectionState == device.StateConnected ||
				snap.ConnectionState == tray.ConnectionStateConnecting {
				t.Fatalf("只读状态投影仍显示在线/连接中：%+v", snap)
			}
			if snap.ConnectionState != tray.ConnectionStateError &&
				snap.ConnectionState != tray.ConnectionStateUnpaired {
				t.Fatalf("只读状态投影必须是终态，实际 %q", snap.ConnectionState)
			}
			if snap.ConnectionState == tray.ConnectionStateError && snap.ConnectionDetail == "" {
				t.Fatal("终态 error 必须有可读说明")
			}
		})
	}
}
