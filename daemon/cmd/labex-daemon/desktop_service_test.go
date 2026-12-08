package main

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/dirlock"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)


func TestDesktopServiceStartsUnpairedWithIPCAvailable(t *testing.T) {
	h := startServiceHarness(t, desktopServiceOptions{})

	status := h.waitStatus(t, tray.ConnectionStateUnpaired, false)
	if status.DaemonVersion != device.EffectiveDaemonVersion() {
		t.Fatalf("ServiceStatus 版本不一致：%q", status.DaemonVersion)
	}
	if status.WindowHostAvailable {
		t.Fatal("G2 仍没有窗口 host，WindowHostAvailable 必须为 false")
	}
	if status.ErrorCode != "" {
		t.Fatalf("未配对不是错误，ErrorCode 必须为空：%q", status.ErrorCode)
	}

	// runtime 锁必须被 service 持有。
	if _, err := dirlock.AcquireRuntime(h.stateDir); err == nil {
		t.Fatal("desktop-service 运行期间必须持有 runtime 锁")
	}
	// 未配对时不得申请任何目录锁。
	workDir := newTestWorkspace(t)
	lock, err := dirlock.Acquire(h.stateDir, "dev-service-1", workDir)
	if err != nil {
		t.Fatalf("未配对时不得持有目录锁：%v", err)
	}
	_ = lock.Unlock()

	// OpenWindow 仍须返回稳定的 host-unavailable。
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := h.client.OpenWindow(ctx); err == nil {
		t.Fatal("没有窗口 host 时 OpenWindow 不得假报成功")
	}
}

// TestDesktopServiceReportsCredentialStoreErrorNotUnpaired 验证 keyring 真实
// 错误显示为 error，不能伪装成未配对。
func TestDesktopServiceReportsCredentialStoreErrorNotUnpaired(t *testing.T) {
	h := startServiceHarness(t, desktopServiceOptions{})
	h.waitStatus(t, tray.ConnectionStateUnpaired, false)

	h.backend.getErr = fmt.Errorf("keyring locked")
	status := h.waitStatus(t, tray.ConnectionStateError, false)
	if status.ErrorCode != desktop.StatusErrorCredentialStore {
		t.Fatalf("凭据库错误码必须是 %q，实际 %q", desktop.StatusErrorCredentialStore, status.ErrorCode)
	}
	if status.ConnectionState == tray.ConnectionStateUnpaired {
		t.Fatal("凭据库错误不得投影成未配对")
	}
}

// TestDesktopServiceStartsChannelAfterExternalPair 验证外部 CLI pair 写入凭据后
// 无需重启即可启动一次 Channel 并取得目录锁。
func TestDesktopServiceStartsChannelAfterExternalPair(t *testing.T) {
	deviceSrv := newTestDeviceServer(t, 0)
	h := startServiceHarness(t, desktopServiceOptions{})
	h.waitStatus(t, tray.ConnectionStateUnpaired, false)

	workDir := newTestWorkspace(t)
	writeTestConfig(t, h.stateDir, []device.Binding{{ProjectID: 42, LocalPath: workDir}})
	saveTestCredentials(t, h.store, deviceSrv.srv.URL)

	status := h.waitStatus(t, device.StateConnected, true)
	if status.ErrorCode != "" {
		t.Fatalf("连接成功后不得带错误码：%q", status.ErrorCode)
	}
	if got := deviceSrv.hellos.Load(); got != 1 {
		t.Fatalf("必须恰好建立一次设备通道，实际 %d 次握手", got)
	}
	// 运行期间目录锁必须被持有。
	if _, err := dirlock.Acquire(h.stateDir, "dev-service-1", workDir); err == nil {
		t.Fatal("已连接时目录锁必须被持有")
	}
}

// TestDesktopServiceDoesNotReloadUnchangedCredentials 验证凭据未变化时不会
// 重复创建 Channel、重复申请目录锁或重启同步运行时。
func TestDesktopServiceDoesNotReloadUnchangedCredentials(t *testing.T) {
	deviceSrv := newTestDeviceServer(t, 0)
	h := startServiceHarness(t, desktopServiceOptions{})

	workDir := newTestWorkspace(t)
	writeTestConfig(t, h.stateDir, []device.Binding{{ProjectID: 42, LocalPath: workDir}})
	saveTestCredentials(t, h.store, deviceSrv.srv.URL)

	h.waitStatus(t, device.StateConnected, true)
	startHellos := deviceSrv.hellos.Load()

	h.service.mu.Lock()
	firstRuntime := h.service.runtime
	firstReloads := len(h.service.reloads)
	h.service.mu.Unlock()

	// 跑十几个 supervisor 周期。
	time.Sleep(400 * time.Millisecond)

	if got := deviceSrv.hellos.Load(); got != startHellos {
		t.Fatalf("凭据未变化时不得重建 Channel，握手次数 %d → %d", startHellos, got)
	}
	h.service.mu.Lock()
	sameRuntime := h.service.runtime == firstRuntime
	reloads := len(h.service.reloads)
	h.service.mu.Unlock()
	if !sameRuntime {
		t.Fatal("凭据未变化时不得替换同步运行时")
	}
	if reloads != firstReloads {
		t.Fatalf("凭据未变化时不得重新加载运行时，次数 %d → %d", firstReloads, reloads)
	}
	if _, err := dirlock.Acquire(h.stateDir, "dev-service-1", workDir); err == nil {
		t.Fatal("目录锁必须持续被持有")
	}
}

// TestDesktopServiceUnpairStopsChannelAndReleasesLocks 验证 unpair 后停止
// Channel、释放目录锁并回到未配对。
func TestDesktopServiceUnpairStopsChannelAndReleasesLocks(t *testing.T) {
	deviceSrv := newTestDeviceServer(t, 0)
	h := startServiceHarness(t, desktopServiceOptions{})

	workDir := newTestWorkspace(t)
	writeTestConfig(t, h.stateDir, []device.Binding{{ProjectID: 42, LocalPath: workDir}})
	saveTestCredentials(t, h.store, deviceSrv.srv.URL)
	h.waitStatus(t, device.StateConnected, true)

	if err := h.store.Clear(); err != nil {
		t.Fatalf("清除测试凭据：%v", err)
	}
	h.waitStatus(t, tray.ConnectionStateUnpaired, false)

	select {
	case <-deviceSrv.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("unpair 后服务端必须观察到连接关闭")
	}
	lock, err := dirlock.Acquire(h.stateDir, "dev-service-1", workDir)
	if err != nil {
		t.Fatalf("unpair 后目录锁必须释放：%v", err)
	}
	_ = lock.Unlock()
}