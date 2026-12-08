package main

import (
	"errors"
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

// TestRevokedClearFailureKeepsAccuratePairedFact 验证 keyring 清除失败时：
// 不能把有凭据说成未配对，不能继续连接这份 revoked 凭据，且如实报告
// 凭据库错误。
func TestRevokedClearFailureKeepsAccuratePairedFact(t *testing.T) {
	deviceSrv, hellos := closeCodeServer(t, device.CloseDeviceRevoked, nil)
	h := startServiceHarness(t, desktopServiceOptions{})
	h.waitState(t, tray.ConnectionStateUnpaired)

	workDir := newTestWorkspace(t)
	writeTestConfig(t, h.stateDir, []device.Binding{{ProjectID: 42, LocalPath: workDir}})
	saveTestCredentials(t, h.store, deviceSrv.URL)

	// 在吊销回调触发前就让删除失败，确保清除路径真的走到失败分支，
	// 而不是先成功后重试。
	h.backend.delErr = errors.New("keyring delete failed")

	status := h.waitState(t, tray.ConnectionStateError)

	// 等清除尝试完成：错误码应从 device_revoked 收敛为凭据库错误。
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		status = h.status(t)
		if status.ErrorCode == desktop.StatusErrorCredentialStore {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	if status.ErrorCode != desktop.StatusErrorCredentialStore {
		t.Fatalf("清除失败必须报告 %q，实际 %q", desktop.StatusErrorCredentialStore, status.ErrorCode)
	}
	// 凭据还在库里，所以「已配对」是事实，不能谎报未配对。
	if !status.Paired {
		t.Fatal("清除失败时凭据仍在，Paired 必须保持 true")
	}
	if !status.PairedKnown {
		t.Fatal("清除失败时配对状态是已知的")
	}
	if status.ConnectionState != tray.ConnectionStateError {
		t.Fatalf("清除失败必须投影为 error，实际 %q", status.ConnectionState)
	}
	if status.ErrorMessage == "" {
		t.Fatal("清除失败必须有可读说明")
	}

	// 不得因这份已吊销的凭据再次握手。
	time.Sleep(h.service.interval * 3)
	if got := hellos.Load(); got != 1 {
		t.Fatalf("revoked 后不得再次握手，实际 %d 次", got)
	}
	if exists, err := h.store.Exists(); err != nil || !exists {
		t.Fatalf("删除失败时凭据必须仍在库里，实际 exists=%v err=%v", exists, err)
	}
}

// TestProtocolRetriesOnlyAfterCredentialsChange 验证 protocol 终态下同一份
// 凭据不再握手，只有凭据确实改变才重新尝试。
func TestProtocolRetriesOnlyAfterCredentialsChange(t *testing.T) {
	firstSrv, firstHellos := closeCodeServer(t, device.CloseProtocolOutOfRange, nil)
	h := startServiceHarness(t, desktopServiceOptions{})
	h.waitState(t, tray.ConnectionStateUnpaired)

	workDir := newTestWorkspace(t)
	writeTestConfig(t, h.stateDir, []device.Binding{{ProjectID: 42, LocalPath: workDir}})
	saveTestCredentials(t, h.store, firstSrv.URL)

	status := h.waitState(t, tray.ConnectionStateError)
	if status.ErrorCode != desktop.StatusErrorProtocol {
		t.Fatalf("错误码必须是 %q，实际 %q", desktop.StatusErrorProtocol, status.ErrorCode)
	}

	// 同一份凭据：多个轮询周期都不得再握手。
	time.Sleep(h.service.interval * 5)
	if got := firstHellos.Load(); got != 1 {
		t.Fatalf("protocol 终态下不得重复握手，实际 %d 次", got)
	}

	// 凭据确实改变（新设备身份 + 新服务端）后必须允许再次尝试。
	secondSrv, secondHellos := closeCodeServer(t, device.CloseProtocolOutOfRange, nil)
	if err := h.store.Save(device.Credentials{
		DeviceID:     "dev-service-changed",
		RefreshToken: "tok-changed",
		ServerURL:    secondSrv.URL,
		DeviceName:   "SERVICE-PC-CHANGED",
	}); err != nil {
		t.Fatalf("写入新凭据：%v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if secondHellos.Load() == 1 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("凭据改变后必须重新尝试，实际握手 %d 次", secondHellos.Load())
}

// TestRevokedThenRepairConnectsNewDevice 验证 revoked 清除后 CLI 重新配对，
// service 无需重启即可用新凭据连上。
func TestRevokedThenRepairConnectsNewDevice(t *testing.T) {
	revokedSrv, _ := closeCodeServer(t, device.CloseDeviceRevoked, nil)
	h := startServiceHarness(t, desktopServiceOptions{})
	h.waitState(t, tray.ConnectionStateUnpaired)

	workDir := newTestWorkspace(t)
	writeTestConfig(t, h.stateDir, []device.Binding{{ProjectID: 42, LocalPath: workDir}})
	saveTestCredentials(t, h.store, revokedSrv.URL)

	if status := h.waitState(t, tray.ConnectionStateError); status.ErrorCode != desktop.StatusErrorRevoked {
		t.Fatalf("错误码必须是 %q，实际 %q", desktop.StatusErrorRevoked, status.ErrorCode)
	}

	// 等 revoked 的清除完成（凭据消失 = 已回到未配对）。
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		exists, err := h.store.Exists()
		if err != nil {
			t.Fatalf("检查凭据：%v", err)
		}
		if !exists {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// CLI 重新配对到一台正常服务端。
	healthySrv := newTestDeviceServer(t, 0)
	if err := h.store.Save(device.Credentials{
		DeviceID:     "dev-repaired",
		RefreshToken: "tok-repaired",
		ServerURL:    healthySrv.srv.URL,
		DeviceName:   "REPAIRED-PC",
	}); err != nil {
		t.Fatalf("重新配对：%v", err)
	}

	status := h.waitStatus(t, device.StateConnected, true)
	if status.ErrorCode != "" {
		t.Fatalf("重新配对成功后不得带错误码：%q", status.ErrorCode)
	}
}
