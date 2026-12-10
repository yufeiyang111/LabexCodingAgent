package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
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

// TestDesktopServiceKeepsRevokedTerminalStateAcrossPollsUntilRepair 确定性验证：
// 设备被吊销并清除本地凭据后，即使 supervisor 后续多次轮询读到 ErrNoCredentials，
// service 仍保持 revoked 终态与错误说明，不被覆盖成 unpaired；直到 CLI 写入新设备身份才恢复连接。
func TestDesktopServiceKeepsRevokedTerminalStateAcrossPollsUntilRepair(t *testing.T) {
	revokedSrv, _ := closeCodeServer(t, device.CloseDeviceRevoked, nil)

	var pairSaved atomic.Bool
	var noCredPolls atomic.Int32
	noCredTick := make(chan struct{}, 32)
	h := startServiceHarnessWithStore(t, func(store *device.CredentialStore) (device.Credentials, error) {
		creds, err := store.Load()
		if pairSaved.Load() && errors.Is(err, device.ErrNoCredentials) {
			noCredPolls.Add(1)
			select {
			case noCredTick <- struct{}{}:
			default:
			}
		}
		return creds, err
	}, nil)
	h.waitState(t, tray.ConnectionStateUnpaired)

	workDir := newTestWorkspace(t)
	writeTestConfig(t, h.stateDir, []device.Binding{{ProjectID: 42, LocalPath: workDir}})
	saveTestCredentials(t, h.store, revokedSrv.URL)
	pairSaved.Store(true)

	// 等待被吊销凭据从存储中删除（表明 clearRevokedCredentials 已完成），
	// 不把第一步的短暂窗口作为竞态前提。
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
		t.Fatal("吊销后旧凭据必须被清除")
	}

	// 确定性等待至少 3 个「无凭据」supervisor 轮询周期完成 dropToUnpaired 分支。
	target := noCredPolls.Load() + 3
	pollDeadline := time.After(5 * time.Second)
	for noCredPolls.Load() < target {
		select {
		case <-noCredTick:
		case <-pollDeadline:
			t.Fatalf("等待 supervisor 完成无凭据轮询超时：current=%d target=%d", noCredPolls.Load(), target)
		}
	}

	status := h.status(t)
	if status.ConnectionState != tray.ConnectionStateError {
		t.Fatalf("吊销终态不得被后续轮询覆盖为 %q（ErrorCode=%q），期望 %q",
			status.ConnectionState, status.ErrorCode, tray.ConnectionStateError)
	}
	if status.ErrorCode != desktop.StatusErrorRevoked {
		t.Fatalf("吊销错误码必须保持为 %q，实际 %q", desktop.StatusErrorRevoked, status.ErrorCode)
	}
	if status.ErrorMessage == "" {
		t.Fatal("吊销错误信息不得为空")
	}
	if status.Paired || !status.PairedKnown {
		t.Fatalf("吊销清凭据后必须为 Paired=false, PairedKnown=true，实际 %+v", status)
	}

	// 重新配对新设备身份后，必须能够无须重启恢复连接并清空错误状态。
	healthySrv := newTestDeviceServer(t, 0)
	if err := h.store.Save(device.Credentials{
		DeviceID:     "dev-repaired-after-polls",
		RefreshToken: "tok-repaired-after-polls",
		ServerURL:    healthySrv.srv.URL,
		DeviceName:   "REPAIRED-PC",
	}); err != nil {
		t.Fatalf("写入新配对凭据：%v", err)
	}
	repaired := h.waitStatus(t, device.StateConnected, true)
	if repaired.ErrorCode != "" || repaired.ErrorMessage != "" {
		t.Fatalf("重配对后错误必须清空，实际 code=%q msg=%q", repaired.ErrorCode, repaired.ErrorMessage)
	}
}

// TestDesktopServiceProtocolTerminalUnpairReturnsToUnpaired 验证非吊销终态（如 protocol）
// 仍允许用户通过主动 unpair 清空凭据并回到未配对。
func TestDesktopServiceProtocolTerminalUnpairReturnsToUnpaired(t *testing.T) {
	protoSrv, _ := closeCodeServer(t, device.CloseProtocolOutOfRange, nil)
	h := startServiceHarness(t, desktopServiceOptions{})
	h.waitState(t, tray.ConnectionStateUnpaired)

	workDir := newTestWorkspace(t)
	writeTestConfig(t, h.stateDir, []device.Binding{{ProjectID: 42, LocalPath: workDir}})
	saveTestCredentials(t, h.store, protoSrv.URL)

	status := h.waitState(t, tray.ConnectionStateError)
	if status.ErrorCode != desktop.StatusErrorProtocol {
		t.Fatalf("错误码必须是 %q，实际 %q", desktop.StatusErrorProtocol, status.ErrorCode)
	}

	if err := h.store.Clear(); err != nil {
		t.Fatalf("主动 unpair 清除凭据失败：%v", err)
	}
	unpaired := h.waitStatus(t, tray.ConnectionStateUnpaired, false)
	if unpaired.ErrorCode != "" || unpaired.ErrorMessage != "" {
		t.Fatalf("主动 unpair 后不得残留错误：code=%q msg=%q", unpaired.ErrorCode, unpaired.ErrorMessage)
	}
}
