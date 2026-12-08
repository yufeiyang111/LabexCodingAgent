package main

import (
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

// TestDesktopServiceUnpairDetachesRunnerAndReleasesLocks 验证 unpair 后
// runner 已 Detach（sender 清空），目录锁已释放。
func TestDesktopServiceUnpairDetachesRunnerAndReleasesLocks(t *testing.T) {
	deviceSrv := newTestDeviceServer(t, 0)
	h := startServiceHarness(t, desktopServiceOptions{})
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

	if err := h.store.Clear(); err != nil {
		t.Fatalf("清除凭据：%v", err)
	}
	h.waitState(t, tray.ConnectionStateUnpaired)

	// 运行时收尾后，runner 不得还挂着 sender（Detach 的全部意义）。
	if senderAttached(rt) {
		t.Fatal("unpair 后 syncRunner 不得仍持有 sender（Detach 未完成）")
	}
	if err := lockUnlock(h.stateDir, "dev-service-1", workDir); err != nil {
		t.Fatalf("unpair 后目录锁必须已释放：%v", err)
	}
}

// TestDesktopServiceShutdownDetachesRunnerAndReleasesLocks 验证 service
// shutdown 后 runner 已 Detach，目录锁与 runtime 锁都已释放。
func TestDesktopServiceShutdownDetachesRunnerAndReleasesLocks(t *testing.T) {
	deviceSrv := newTestDeviceServer(t, 0)
	h := startServiceHarness(t, desktopServiceOptions{})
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
		t.Fatal("Shutdown 后 desktop-service 未退出")
	}

	// shutdown 完成后：Detach 已完成、目录锁与 runtime 锁都已释放。
	if senderAttached(rt) {
		t.Fatal("shutdown 后 syncRunner 不得仍持有 sender（Detach 未完成）")
	}
	if err := lockUnlock(h.stateDir, "dev-service-1", workDir); err != nil {
		t.Fatalf("shutdown 后目录锁必须已释放：%v", err)
	}
	waitForRuntimeLockReleased(t, h.stateDir)
}

// senderAttached 报告 runtime 的 syncRunner 是否仍持有 sender。
//
// Detach 的语义就是清空 sender；仍非 nil 说明 Detach 没跑完。
func senderAttached(rt *pairedRuntime) bool {
	if rt == nil || rt.runner == nil {
		return false
	}
	return rt.runner.hasSender()
}
