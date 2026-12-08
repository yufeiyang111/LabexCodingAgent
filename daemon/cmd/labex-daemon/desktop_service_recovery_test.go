package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/dirlock"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

// TestDesktopServiceRecoversAfterBindingConfigurationError 验证配置/绑定错误
// 不残留部分锁，且 service 保持可恢复重试。
func TestDesktopServiceRecoversAfterBindingConfigurationError(t *testing.T) {
	deviceSrv := newTestDeviceServer(t, 0)
	h := startServiceHarness(t, desktopServiceOptions{})

	workDir := newTestWorkspace(t)
	// 两个 project 指向同一目录：resolveBindings 必须拒绝。
	writeTestConfig(t, h.stateDir, []device.Binding{
		{ProjectID: 42, LocalPath: workDir},
		{ProjectID: 43, LocalPath: workDir},
	})
	saveTestCredentials(t, h.store, deviceSrv.srv.URL)

	status := h.waitStatus(t, tray.ConnectionStateError, true)
	if status.ErrorCode != desktop.StatusErrorBindingConflict {
		t.Fatalf("绑定冲突错误码必须是 %q，实际 %q", desktop.StatusErrorBindingConflict, status.ErrorCode)
	}
	// 不得残留部分锁。
	lock, err := dirlock.Acquire(h.stateDir, "dev-service-1", workDir)
	if err != nil {
		t.Fatalf("绑定冲突后不得残留目录锁：%v", err)
	}
	_ = lock.Unlock()

	// 修正配置后，下一个 supervisor 周期必须自行恢复。
	writeTestConfig(t, h.stateDir, []device.Binding{{ProjectID: 42, LocalPath: workDir}})
	h.waitStatus(t, device.StateConnected, true)
	if got := deviceSrv.hellos.Load(); got != 1 {
		t.Fatalf("恢复后必须恰好建立一次连接，实际 %d 次", got)
	}
}

// TestDesktopServiceRecoversAfterDirectoryLockConflict 验证目录锁被别的进程
// 占用时进入可恢复错误，释放后能自行重试成功。
func TestDesktopServiceRecoversAfterDirectoryLockConflict(t *testing.T) {
	deviceSrv := newTestDeviceServer(t, 0)
	h := startServiceHarness(t, desktopServiceOptions{})

	workDir := newTestWorkspace(t)
	writeTestConfig(t, h.stateDir, []device.Binding{{ProjectID: 42, LocalPath: workDir}})
	// 用同一设备身份占住同一个目录：目录锁键是 {device_id, canonicalPath}，
	// 这才是真实的跨进程冲突形态。
	foreign, err := dirlock.Acquire(h.stateDir, "dev-service-1", workDir)
	if err != nil {
		t.Fatalf("预占目录锁：%v", err)
	}

	saveTestCredentials(t, h.store, deviceSrv.srv.URL)
	status := h.waitStatus(t, tray.ConnectionStateError, true)
	if status.ErrorCode != desktop.StatusErrorDirectoryLock {
		t.Fatalf("目录锁冲突错误码必须是 %q，实际 %q", desktop.StatusErrorDirectoryLock, status.ErrorCode)
	}
	if got := deviceSrv.hellos.Load(); got != 0 {
		t.Fatalf("目录锁冲突时不得建立 Channel，实际 %d 次握手", got)
	}

	// 释放冲突后，下一个周期必须自行恢复。
	if err := foreign.Unlock(); err != nil {
		t.Fatalf("释放预占锁：%v", err)
	}
	h.waitStatus(t, device.StateConnected, true)
	if _, err := dirlock.Acquire(h.stateDir, "dev-service-1", workDir); err == nil {
		t.Fatal("恢复后目录锁必须被 service 持有")
	}
}

// TestDesktopServiceStatusNeverLeaksSecretsOrPaths 验证 IPC 状态投影不含
// refresh token、session ticket、路径或 capability。
func TestDesktopServiceStatusNeverLeaksSecretsOrPaths(t *testing.T) {
	deviceSrv := newTestDeviceServer(t, 0)
	h := startServiceHarness(t, desktopServiceOptions{})

	workDir := newTestWorkspace(t)
	writeTestConfig(t, h.stateDir, []device.Binding{{ProjectID: 42, LocalPath: workDir}})
	saveTestCredentials(t, h.store, deviceSrv.srv.URL)
	h.waitStatus(t, device.StateConnected, true)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	conn, err := desktop.Dial(ctx, h.endpoint)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if err := desktop.WriteFrame(conn, desktop.Envelope{
		Version: desktop.ProtocolVersion, ID: "leak-check", Command: desktop.CommandServiceStatus,
	}); err != nil {
		t.Fatalf("写状态请求：%v", err)
	}
	resp, err := desktop.ReadFrame(conn)
	if err != nil {
		t.Fatalf("读状态响应：%v", err)
	}
	raw := strings.ToLower(string(resp.Payload))
	for _, banned := range []string{
		"tok-service-never-leak", "tk-never-leak", "refreshtoken", "refresh_token",
		"session_ticket", "capabilit", "statedir", "localpath", strings.ToLower(workDir),
	} {
		if strings.Contains(raw, strings.ToLower(banned)) {
			t.Fatalf("IPC 状态不得包含 %q：%s", banned, raw)
		}
	}
}

// TestDesktopServiceShutdownWaitsForInflightWorkBeforeReleasingLocks 验证
// shutdown 先等在途工作收尾，再释放目录锁；runtime 锁最后释放。
func TestDesktopServiceShutdownWaitsForInflightWorkBeforeReleasingLocks(t *testing.T) {
	deviceSrv := newTestDeviceServer(t, 1) // pending=1：连接后启动兜底对账，先 sleep 250ms
	h := startServiceHarness(t, desktopServiceOptions{})

	workDir := newTestWorkspace(t)
	writeTestConfig(t, h.stateDir, []device.Binding{{ProjectID: 42, LocalPath: workDir}})
	saveTestCredentials(t, h.store, deviceSrv.srv.URL)
	h.waitStatus(t, device.StateConnected, true)

	// 等兜底对账真正开始（它会先 sleep 250ms 再发 sync.pull）。
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && deviceSrv.pulls.Load() == 0 {
		time.Sleep(10 * time.Millisecond)
	}

	done := make(chan error, 1)
	go func() { done <- h.shutdownByIPC() }()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Shutdown: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Shutdown 未完成")
	}

	// service 完全退出后再断言两个锁都已释放。
	select {
	case err := <-h.done:
		h.exited = true
		if err != nil {
			t.Fatalf("desktop-service 退出错误：%v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Shutdown 后 desktop-service 未退出")
	}

	lock, err := dirlock.Acquire(h.stateDir, "dev-service-1", workDir)
	if err != nil {
		t.Fatalf("service 退出后目录锁必须已释放：%v", err)
	}
	_ = lock.Unlock()
	waitForRuntimeLockReleased(t, h.stateDir)
}
