package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/dirlock"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

// TestDesktopServiceProjectsRevokedWithoutDeadlock 验证设备被吊销时：
// 不因「回调里等自己」而死锁，目录锁被释放，状态投影为可恢复错误。
func TestDesktopServiceProjectsRevokedWithoutDeadlock(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, _, _ = conn.ReadMessage()
		_ = conn.WriteMessage(websocket.CloseMessage,
			websocket.FormatCloseMessage(device.CloseDeviceRevoked, "revoked in service test"))
	}))
	defer srv.Close()

	h := startServiceHarness(t, desktopServiceOptions{})

	workDir := newTestWorkspace(t)
	writeTestConfig(t, h.stateDir, []device.Binding{{ProjectID: 42, LocalPath: workDir}})
	saveTestCredentials(t, h.store, srv.URL)

	status := h.waitStatus(t, tray.ConnectionStateError, false)
	if status.ErrorCode != desktop.StatusErrorRevoked {
		t.Fatalf("吊销错误码必须是 %q，实际 %q", desktop.StatusErrorRevoked, status.ErrorCode)
	}

	// 目录锁必须在吊销后释放：旧实现会卡在「回调等自己」的死锁上。
	deadline := time.Now().Add(5 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		lock, err := dirlock.Acquire(h.stateDir, "dev-service-1", workDir)
		if err == nil {
			_ = lock.Unlock()
			return
		}
		lastErr = err
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("吊销后目录锁必须释放：%v", lastErr)
}

// TestDesktopServiceStatusLeavesUnpairedPromptlyAfterPair 验证凭据写入后
// 状态在轮询周期内离开 unpaired，不会长期停留在未配对。
func TestDesktopServiceStatusLeavesUnpairedPromptlyAfterPair(t *testing.T) {
	deviceSrv := newTestDeviceServer(t, 0)
	h := startServiceHarness(t, desktopServiceOptions{})

	workDir := newTestWorkspace(t)
	writeTestConfig(t, h.stateDir, []device.Binding{{ProjectID: 42, LocalPath: workDir}})
	saveTestCredentials(t, h.store, deviceSrv.srv.URL)

	// 只要求在一个轮询周期级别内离开 unpaired，并最终连上。
	h.waitStatus(t, device.StateConnected, true)
}
