package main

import (
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

// TestReadOnlyProjectionShowsPairedIdentity 验证已配对连接后，只读投影
// 会显示真实的设备身份，而不是空字符串。
func TestReadOnlyProjectionShowsPairedIdentity(t *testing.T) {
	deviceSrv := newTestDeviceServer(t, 0)
	h := startServiceHarness(t, desktopServiceOptions{})
	h.waitState(t, tray.ConnectionStateUnpaired)

	workDir := newTestWorkspace(t)
	writeTestConfig(t, h.stateDir, []device.Binding{{ProjectID: 42, LocalPath: workDir}})
	saveTestCredentials(t, h.store, deviceSrv.srv.URL)
	h.waitStatus(t, device.StateConnected, true)

	// 连接回调里的投影刷新与 waitStatus 观察到的 IPC 状态是两条路径：
	// 等只读投影真正看到身份，而不是假设它已先完成。
	snap := h.waitProjectionDevice(t, "dev-service-1")
	if snap.DeviceName != "SERVICE-PC" {
		t.Fatalf("只读投影必须显示真实设备名，实际 %q", snap.DeviceName)
	}
	if snap.ServerURL != deviceSrv.srv.URL {
		t.Fatalf("只读投影必须显示云端地址，实际 %q", snap.ServerURL)
	}
	if !snap.Paired || !snap.PairedKnown {
		t.Fatalf("已配对连接后投影必须为已配对且已知：%+v", snap)
	}
}

// waitProjectionDevice 等待只读投影显示指定设备 ID。
func (h *serviceHarness) waitProjectionDevice(t *testing.T, deviceID string) tray.Snapshot {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var last tray.Snapshot
	for time.Now().Before(deadline) {
		last = h.service.hub.Snapshot()
		if last.DeviceID == deviceID {
			return last
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("只读投影未显示设备 %q，最后一次：%+v", deviceID, last)
	return last
}

// TestReadOnlyProjectionClearsIdentityAfterUnpair 验证 unpair 后设备身份被
// 清除，不残留上一台设备的信息。
func TestReadOnlyProjectionClearsIdentityAfterUnpair(t *testing.T) {
	deviceSrv := newTestDeviceServer(t, 0)
	h := startServiceHarness(t, desktopServiceOptions{})
	h.waitState(t, tray.ConnectionStateUnpaired)

	workDir := newTestWorkspace(t)
	writeTestConfig(t, h.stateDir, []device.Binding{{ProjectID: 42, LocalPath: workDir}})
	saveTestCredentials(t, h.store, deviceSrv.srv.URL)
	h.waitStatus(t, device.StateConnected, true)

	if err := h.store.Clear(); err != nil {
		t.Fatalf("清除凭据：%v", err)
	}
	h.waitState(t, tray.ConnectionStateUnpaired)

	// 等只读投影也完成身份清除：IPC 状态与投影是两条独立刷新路径。
	deadline := time.Now().Add(5 * time.Second)
	var snap tray.Snapshot
	for time.Now().Before(deadline) {
		snap = h.service.hub.Snapshot()
		if snap.ConnectionState == tray.ConnectionStateUnpaired && snap.DeviceID == "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if snap.DeviceID != "" || snap.DeviceName != "" || snap.ServerURL != "" {
		t.Fatalf("unpair 后必须清除设备身份投影：%+v", snap)
	}
	if snap.Paired || !snap.PairedKnown {
		t.Fatalf("unpair 后必须是已确认的未配对：%+v", snap)
	}
}
