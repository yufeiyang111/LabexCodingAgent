package main

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/dirlock"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

// slowSyncRunner 是可控的 SyncRunner 替身：Handle 会卡在 barrier 上，
// 用来验证在途同步消息处理确实被 shutdown 等待。
type slowSyncRunner struct {
	entered chan struct{}
	release chan struct{}
	done    atomic.Int32
}

func (r *slowSyncRunner) Attach(device.SyncSender) {}

func (r *slowSyncRunner) Detach() { r.done.Add(1) }

func (r *slowSyncRunner) Handle(string, json.RawMessage) error {
	select {
	case r.entered <- struct{}{}:
	default:
	}
	<-r.release
	return nil
}

// TestShutdownWaitsForInFlightSyncMessageHandling 验证 shutdown 会等待在途
// sync 消息处理收尾，而不是只等一个永远为空的 WaitGroup。
//
// 生产路径里每条 sync.* 消息的处理都必须登记到 workWg；否则「等在途同步
// 写盘」只是注释，没有任何实际等待。
func TestShutdownWaitsForInFlightSyncMessageHandling(t *testing.T) {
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
	if rt == nil || rt.runner == nil {
		t.Fatal("运行时与 runner 必须已建立")
	}

	// 用可控替身替换 runner 的同步处理，模拟一条正在写盘的消息。
	blocker := &slowSyncRunner{entered: make(chan struct{}, 1), release: make(chan struct{})}
	h.service.mu.Lock()
	rt.runner.handleOverride = blocker.Handle
	h.service.mu.Unlock()

	handled := make(chan struct{})
	go func() {
		defer close(handled)
		_ = rt.runner.Handle("sync.notify", json.RawMessage(`{"workspace_id":"42"}`))
	}()

	select {
	case <-blocker.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("同步处理未开始")
	}

	drainDone := make(chan struct{})
	go func() {
		h.service.drain()
		close(drainDone)
	}()

	// 在途同步未放行：drain 不得完成，目录锁不得释放。
	select {
	case <-drainDone:
		t.Fatal("在途同步未结束时 drain 不得完成")
	case <-time.After(150 * time.Millisecond):
	}
	if err := lockUnlock(h.stateDir, "dev-service-1", workDir); err == nil {
		t.Fatal("在途同步未结束时目录锁不得释放")
	}

	close(blocker.release)
	<-handled

	select {
	case <-drainDone:
	case <-time.After(10 * time.Second):
		t.Fatal("放行后 drain 未完成")
	}

	// drain 完成后尚未调用 releaseLocks 前，目录锁仍必须保持持有。
	if err := lockUnlock(h.stateDir, "dev-service-1", workDir); err == nil {
		t.Fatal("drain 不得提前释放目录锁（需先关闭 HTTP/IPC）")
	}

	h.service.releaseLocks()
	if err := lockUnlock(h.stateDir, "dev-service-1", workDir); err != nil {
		t.Fatalf("releaseLocks 完成后目录锁必须释放：%v", err)
	}
	_ = dirlock.AcquireRuntime
	_ = context.Background
}
