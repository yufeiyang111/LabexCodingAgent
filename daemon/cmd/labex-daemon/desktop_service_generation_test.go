package main

import (
	"errors"
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/dirlock"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

// errTestKeyringLocked 模拟系统凭据库暂时不可用（不是「没有凭据」）。
var errTestKeyringLocked = errors.New("keyring locked")

// TestStaleFatalCallbackDoesNotClobberRepairedRuntime 验证旧 runtime 的迟到
// fatal 回调不会误清理 re-pair 之后的新运行时。
//
// 用确定性方式模拟：拿到旧 runtime 的引用在重建之后再调用它的回调。
// 真实世界里这条回调来自旧 Channel goroutine，可能晚到任意时刻。
func TestStaleFatalCallbackDoesNotClobberRepairedRuntime(t *testing.T) {
	firstServer := newTestDeviceServer(t, 0)
	secondServer := newTestDeviceServer(t, 0)
	h := startServiceHarness(t, desktopServiceOptions{})

	workDir := newTestWorkspace(t)
	writeTestConfig(t, h.stateDir, []device.Binding{{ProjectID: 42, LocalPath: workDir}})
	saveTestCredentials(t, h.store, firstServer.srv.URL)
	h.waitStatus(t, device.StateConnected, true)

	h.service.mu.Lock()
	oldRuntime := h.service.runtime
	h.service.mu.Unlock()
	if oldRuntime == nil {
		t.Fatal("首个运行时必须已建立")
	}

	// re-pair：换到另一台服务端，触发运行时重建。
	if err := h.store.Save(device.Credentials{
		DeviceID:     "dev-service-2",
		RefreshToken: "tok-second",
		ServerURL:    secondServer.srv.URL,
		DeviceName:   "SERVICE-PC-2",
	}); err != nil {
		t.Fatalf("重新配对：%v", err)
	}
	h.waitStatus(t, device.StateConnected, true)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		h.service.mu.Lock()
		replaced := h.service.runtime != nil && h.service.runtime != oldRuntime
		h.service.mu.Unlock()
		if replaced {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// 旧 runtime 的迟到回调：必须被识别为过期，不得改动新运行时。
	h.service.onChannelFatal(oldRuntime, device.ErrDeviceRevoked)

	h.service.mu.Lock()
	current := h.service.runtime
	phase := h.service.phase
	status := h.service.status
	h.service.mu.Unlock()

	if current == nil || current == oldRuntime {
		t.Fatalf("旧回调不得清空或替换新运行时：current=%p old=%p", current, oldRuntime)
	}
	if phase != servicePhaseRunning {
		t.Fatalf("旧回调不得把阶段改成 %v", phase)
	}
	if status.ErrorCode != "" {
		t.Fatalf("旧回调不得写入错误码：%q", status.ErrorCode)
	}
	if status.ConnectionState == tray.ConnectionStateError {
		t.Fatal("旧回调不得把新运行时的连接态覆盖成 error")
	}
	if !status.Paired {
		t.Fatal("旧回调不得把已配对新状态改成未配对")
	}

	// 新运行时的目录锁必须仍然有效。
	if _, err := dirlock.Acquire(h.stateDir, "dev-service-2", workDir); err == nil {
		t.Fatal("旧回调不得释放新运行时的目录锁")
	}
}

// TestStaleFatalCallbackDoesNotOverwriteUnpaired 验证 unpair 之后旧 runtime 的
// 迟到回调不会把状态从 unpaired 覆盖成 error。
func TestStaleFatalCallbackDoesNotOverwriteUnpaired(t *testing.T) {
	deviceSrv := newTestDeviceServer(t, 0)
	h := startServiceHarness(t, desktopServiceOptions{})

	workDir := newTestWorkspace(t)
	writeTestConfig(t, h.stateDir, []device.Binding{{ProjectID: 42, LocalPath: workDir}})
	saveTestCredentials(t, h.store, deviceSrv.srv.URL)
	h.waitStatus(t, device.StateConnected, true)

	h.service.mu.Lock()
	oldRuntime := h.service.runtime
	h.service.mu.Unlock()

	if err := h.store.Clear(); err != nil {
		t.Fatalf("清除凭据：%v", err)
	}
	h.waitStatus(t, tray.ConnectionStateUnpaired, false)

	// 迟到回调出现在已经回到 unpaired 之后。
	h.service.onChannelFatal(oldRuntime, device.ErrProtocolOutOfRange)

	status := h.status(t)
	if status.ConnectionState != tray.ConnectionStateUnpaired {
		t.Fatalf("旧回调不得把 unpaired 覆盖成 %q", status.ConnectionState)
	}
	if status.ErrorCode != "" {
		t.Fatalf("旧回调不得写入错误码：%q", status.ErrorCode)
	}
	if status.Paired {
		t.Fatal("unpaired 状态下 Paired 必须为 false")
	}
	if err := lockUnlock(h.stateDir, "dev-service-1", workDir); err != nil {
		t.Fatalf("unpair 后目录锁必须已释放：%v", err)
	}
}

// lockUnlock 确认目录锁可取得后立刻释放，避免测试自己长期占用锁文件；
// 在 Windows 上允许短暂轮询以避开 Defender 对刚关闭锁文件的扫描窗口。
func lockUnlock(stateDir, deviceID, workDir string) error {
	deadline := time.Now().Add(2 * time.Second)
	var lastErr error
	for {
		lock, err := dirlock.Acquire(stateDir, deviceID, workDir)
		if err == nil {
			return lock.Unlock()
		}
		lastErr = err
		if !time.Now().Before(deadline) {
			return lastErr
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestCredentialFailureKeepsKnownPairedState 验证「已配对并正常运行后凭据库
// 暂时失败」不能把最近已知的 Paired=true 无条件改成 false。
func TestCredentialFailureAfterPairingKeepsKnownState(t *testing.T) {
	deviceSrv := newTestDeviceServer(t, 0)
	h := startServiceHarness(t, desktopServiceOptions{})

	status := h.waitState(t, tray.ConnectionStateUnpaired)
	if !status.PairedKnown {
		t.Fatal("首次成功读到「无凭据」后 PairedKnown 必须为 true")
	}
	if status.Paired {
		t.Fatal("读到「无凭据」时 Paired 必须为 false")
	}

	workDir := newTestWorkspace(t)
	writeTestConfig(t, h.stateDir, []device.Binding{{ProjectID: 42, LocalPath: workDir}})
	saveTestCredentials(t, h.store, deviceSrv.srv.URL)
	h.waitStatus(t, device.StateConnected, true)

	// 连接正常后再让凭据库暂时不可用。
	h.backend.getErr = errTestKeyringLocked

	status = h.waitState(t, tray.ConnectionStateError)
	if status.ErrorCode != desktop.StatusErrorCredentialStore {
		t.Fatalf("错误码必须是 %q，实际 %q", desktop.StatusErrorCredentialStore, status.ErrorCode)
	}
	if !status.Paired {
		t.Fatal("已配对后凭据库暂时失败，不得把 Paired 改成 false")
	}
	if !status.PairedKnown {
		t.Fatal("已确认配对过，PairedKnown 必须保持 true")
	}
	if !status.CredentialRefreshFailed {
		t.Fatal("必须标记这一轮凭据刷新失败")
	}
}

// TestInitialCredentialFailureReportsUnknownNotUnpaired 验证启动时第一次读取
// 凭据就失败时，投影为 unknown，而不是把未知当成未配对。
func TestInitialCredentialFailureReportsUnknownNotUnpaired(t *testing.T) {
	cfgRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)

	store, backend := useTestKeyringStore(t)
	backend.getErr = errTestKeyringLocked

	h := startServiceHarness(t, desktopServiceOptions{store: store})

	// 首轮 supervisor 会立刻执行；等它把凭据库错误投影出来，
	// 而不是假设 startServiceHarness 返回时已经跑完。
	status := h.waitState(t, tray.ConnectionStateError)
	if status.Paired {
		t.Fatal("首次读取失败时不得声称已配对")
	}
	if status.PairedKnown {
		t.Fatal("首次读取失败时 PairedKnown 必须为 false（未知不是未配对）")
	}
	if status.ErrorCode != desktop.StatusErrorCredentialStore {
		t.Fatalf("错误码必须是 %q，实际 %q", desktop.StatusErrorCredentialStore, status.ErrorCode)
	}
	if status.ConnectionState == tray.ConnectionStateUnpaired {
		t.Fatal("凭据库不可用不得投影成 unpaired")
	}
}
