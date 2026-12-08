package main

import (
	"errors"
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

// TestReadOnlyProjectionShowsUnknownOnFirstKeyringFailure 验证只读投影在
// 首次读取凭据失败时显示 unknown，而不是把 paired=false 显示成「未配对」。
func TestReadOnlyProjectionShowsUnknownOnFirstKeyringFailure(t *testing.T) {
	cfgRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)

	store, backend := useTestKeyringStore(t)
	backend.getErr = errTestKeyringLocked

	hub := buildServiceStateHub(store, device.DefaultStateDir())
	snap := hub.Snapshot()

	if snap.Paired {
		t.Fatal("首次读取失败时不得声称已配对")
	}
	if snap.PairedKnown {
		t.Fatal("首次读取失败时 PairedKnown 必须为 false（未知不是未配对）")
	}
	if snap.ConnectionState != tray.ConnectionStateUnknown {
		t.Fatalf("只读投影必须是 unknown，实际 %q", snap.ConnectionState)
	}
	if snap.ConnectionLabel != tray.ConnectionLabel(tray.ConnectionStateUnknown) {
		t.Fatalf("unknown 必须有明确文案，实际 %q", snap.ConnectionLabel)
	}
	if snap.ConnectionDetail == "" {
		t.Fatal("unknown 必须有可读说明")
	}
	if snap.CredentialError == "" {
		t.Fatal("unknown 必须同时报告凭据库错误")
	}
}

// TestReadOnlyProjectionKeepsKnownPairedAfterRefreshFailure 验证已确认配对后
// 刷新失败时保留最近已知的 paired 状态。
func TestReadOnlyProjectionKeepsKnownPairedAfterRefreshFailure(t *testing.T) {
	cfgRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)

	store, backend := useTestKeyringStore(t)
	if err := store.Save(device.Credentials{
		DeviceID:     "dev-known",
		RefreshToken: "tok-known",
		ServerURL:    "https://example.invalid",
		DeviceName:   "KNOWN-PC",
	}); err != nil {
		t.Fatalf("写入凭据：%v", err)
	}
	hub := buildServiceStateHub(store, device.DefaultStateDir())

	// 首次成功读取：已确认配对。
	snap := hub.Snapshot()
	if !snap.Paired || !snap.PairedKnown {
		t.Fatalf("首次成功读取后必须是已配对且已知：%+v", snap)
	}

	// 之后凭据库暂时失败。
	backend.getErr = errTestKeyringLocked
	hub.RefreshFromSources()
	snap = hub.Snapshot()

	if !snap.Paired {
		t.Fatal("已确认配对后刷新失败，不得把 paired 改成 false")
	}
	if !snap.PairedKnown {
		t.Fatal("已确认配对后刷新失败，PairedKnown 必须保持 true")
	}
	if !snap.CredentialRefreshFailed {
		t.Fatal("必须标记本轮凭据刷新失败")
	}
	if snap.ConnectionState != tray.ConnectionStateError {
		t.Fatalf("刷新失败必须投影为 error，实际 %q", snap.ConnectionState)
	}
}

// TestReadOnlyProjectionShowsUnpairedOnlyWhenConfirmed 验证只有明确读到
// 「没有凭据」才显示未配对。
func TestReadOnlyProjectionShowsUnpairedOnlyWhenConfirmed(t *testing.T) {
	cfgRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)

	store, _ := useTestKeyringStore(t)
	hub := buildServiceStateHub(store, device.DefaultStateDir())
	snap := hub.Snapshot()

	if snap.Paired {
		t.Fatal("没有凭据时不得报告已配对")
	}
	if !snap.PairedKnown {
		t.Fatal("明确读到无凭据时 PairedKnown 必须为 true")
	}
	if snap.ConnectionState != tray.ConnectionStateUnpaired {
		t.Fatalf("必须是 unpaired，实际 %q", snap.ConnectionState)
	}
	if snap.CredentialError != "" {
		t.Fatalf("未配对不是错误：%q", snap.CredentialError)
	}
}

// TestFatalCallbackBarrierOrdersBeforeRuntimeReplacement 用 channel barrier
// 验证「callback 完成」与「runtime replacement / unpair」的排序。
//
// 策略是等待 callback：replacement 必须等旧 runtime 的 fatal callback 结束，
// 期间不得释放目录锁。
func TestFatalCallbackBarrierOrdersBeforeRuntimeReplacement(t *testing.T) {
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

	// 用 barrier 卡住 fatal 回调：回调内部由测试持有的钩子放行。
	callbackEntered := make(chan struct{}, 1)
	callbackRelease := make(chan struct{})
	h.service.mu.Lock()
	h.service.beforeFatalHook = func() {
		select {
		case callbackEntered <- struct{}{}:
		default:
		}
		<-callbackRelease
	}
	h.service.mu.Unlock()

	callbackDone := make(chan struct{})
	go func() {
		defer close(callbackDone)
		h.service.onChannelFatal(rt, device.ErrDeviceRevoked)
	}()

	select {
	case <-callbackEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("fatal 回调未进入 barrier")
	}

	// 回调仍被卡住：目录锁不得释放，状态不得已经完成。
	if err := lockUnlock(h.stateDir, "dev-service-1", workDir); err == nil {
		t.Fatal("callback 未完成时不得释放目录锁")
	}

	close(callbackRelease)
	select {
	case <-callbackDone:
	case <-time.After(5 * time.Second):
		t.Fatal("放行后 callback 未完成")
	}

	// callback 完成后锁才可重新取得。
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if err := lockUnlock(h.stateDir, "dev-service-1", workDir); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("callback 完成后目录锁必须释放")
}

var _ = errors.Is
var _ = desktop.ServiceStatus{}
