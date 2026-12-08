package main

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

// TestConcurrentAndRepeatedIPCShutdownIsIdempotent 验证并发与重复的 IPC
// Shutdown 请求都收到完整成功响应，cleanup 与锁释放只执行一次且不 panic。
func TestConcurrentAndRepeatedIPCShutdownIsIdempotent(t *testing.T) {
	deviceSrv := newTestDeviceServer(t, 0)
	var beforeUnlockCalls atomic.Int32

	h := startServiceHarness(t, desktopServiceOptions{
		onBeforeRuntimeUnlock: func() {
			beforeUnlockCalls.Add(1)
		},
	})
	h.waitState(t, tray.ConnectionStateUnpaired)

	workDir := newTestWorkspace(t)
	writeTestConfig(t, h.stateDir, []device.Binding{{ProjectID: 42, LocalPath: workDir}})
	saveTestCredentials(t, h.store, deviceSrv.srv.URL)
	h.waitStatus(t, device.StateConnected, true)

	releaseWork, ok := h.service.trackWork()
	if !ok {
		t.Fatal("运行中必须能登记在途工作")
	}

	const clients = 16
	ready := make(chan struct{})
	results := make(chan error, clients)
	var wg sync.WaitGroup
	wg.Add(clients)
	for i := 0; i < clients; i++ {
		go func() {
			defer wg.Done()
			<-ready
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			results <- desktop.NewClient(h.endpoint).Shutdown(ctx)
		}()
	}
	close(ready)
	wg.Wait()
	close(results)

	for err := range results {
		if err != nil {
			t.Fatalf("并发 Shutdown 每个客户端都必须收到完整成功响应：%v", err)
		}
	}

	// cleanup 期间再次手动调用服务内部状态切换与收尾原语也必须幂等不 panic。
	h.service.stopAccepting()
	h.service.stopAccepting()
	releaseWork()
	h.service.drain()
	h.service.drain()
	h.service.releaseLocks()
	h.service.releaseLocks()

	select {
	case err := <-h.done:
		h.exited = true
		if err != nil {
			t.Fatalf("desktop-service 退出错误：%v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("desktop-service 未退出")
	}

	if got := beforeUnlockCalls.Load(); got != 1 {
		t.Fatalf("主循环退出清理必须只执行一次，实际 %d 次", got)
	}
	if err := lockUnlock(h.stateDir, "dev-service-1", workDir); err != nil {
		t.Fatalf("退出后目录锁必须释放：%v", err)
	}
	waitForRuntimeLockReleased(t, h.stateDir)
}

// TestFatalCallbackDuringShutdownWaitsAndKeepsDirLockUntilHTTPClosed 验证
// 在途 onChannelFatal 回调期间触发 shutdown 时，service 必须等待 fatal 回调完成，
// 且将目录锁保留到 HTTP/IPC 关闭之后才释放。
func TestFatalCallbackDuringShutdownWaitsAndKeepsDirLockUntilHTTPClosed(t *testing.T) {
	deviceSrv := newTestDeviceServer(t, 0)
	fatalEntered := make(chan struct{}, 1)
	fatalRelease := make(chan struct{})
	httpEntered := make(chan struct{}, 1)
	httpRelease := make(chan struct{})

	h := startServiceHarness(t, desktopServiceOptions{
		startUI: func(hub *tray.StateHub) (desktopUIServer, error) {
			realUI, err := tray.StartUIServer(hub)
			if err != nil {
				return nil, err
			}
			return &barrierUIServer{real: realUI, entered: httpEntered, release: httpRelease}, nil
		},
	})
	t.Cleanup(func() {
		closeOnceSafe(fatalRelease)
		closeOnceSafe(httpRelease)
	})

	h.waitState(t, tray.ConnectionStateUnpaired)
	workDir := newTestWorkspace(t)
	writeTestConfig(t, h.stateDir, []device.Binding{{ProjectID: 42, LocalPath: workDir}})
	saveTestCredentials(t, h.store, deviceSrv.srv.URL)
	h.waitStatus(t, device.StateConnected, true)

	h.service.mu.Lock()
	rt := h.service.runtime
	h.service.beforeFatalHook = func() {
		select {
		case fatalEntered <- struct{}{}:
		default:
		}
		<-fatalRelease
	}
	h.service.mu.Unlock()

	fatalDone := make(chan struct{})
	go func() {
		defer close(fatalDone)
		h.service.onChannelFatal(rt, device.ErrProtocolOutOfRange)
	}()
	awaitSignal(t, fatalEntered, "fatal 回调未进入 barrier")

	if err := h.shutdownByIPC(); err != nil {
		t.Fatalf("IPC Shutdown: %v", err)
	}
	// fatal 未完成前不得进入 HTTP 关闭，目录锁仍被持有。
	select {
	case <-httpEntered:
		t.Fatal("fatal 回调未完成前不得进入 HTTP 关闭")
	default:
	}
	assertDirAndRuntimeLocked(t, h.stateDir, "dev-service-1", workDir, "fatal 回调未完成时")

	// 放行 fatal 回调，此时已处于 shutdown，目录锁必须留到 HTTP 关闭后才释放。
	closeOnceSafe(fatalRelease)
	<-fatalDone
	awaitSignal(t, httpEntered, "fatal 回调完成后必须进入 HTTP 关闭")
	assertDirAndRuntimeLocked(t, h.stateDir, "dev-service-1", workDir, "HTTP 尚未关闭完成时")

	closeOnceSafe(httpRelease)
	select {
	case err := <-h.done:
		h.exited = true
		if err != nil {
			t.Fatalf("desktop-service 退出错误：%v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("desktop-service 未退出")
	}
	if err := lockUnlock(h.stateDir, "dev-service-1", workDir); err != nil {
		t.Fatalf("HTTP/IPC 关闭完成后目录锁必须释放：%v", err)
	}
	waitForRuntimeLockReleased(t, h.stateDir)
}
