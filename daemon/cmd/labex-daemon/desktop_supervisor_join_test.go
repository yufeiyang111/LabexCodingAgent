package main

import (
	"context"
	"sync"
	stdsync "sync"
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/dirlock"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

// blockingStore 是一个可控的凭据读取替身：能在 Load 内卡住指定轮次，
// 让测试确定性地观察到「一轮 supervisor 正在进行」。
type blockingStore struct {
	mu sync.Mutex
	// gate 非 nil 时，Load 进入后先向 entered 发信号，再等 gate 放行。
	gate    chan struct{}
	entered chan struct{}
	// blockOnce 为 true 时只阻塞一次，之后直通。
	blockOnce bool
	blocked   bool
	backend   *cliFakeBackend
}

func (s *blockingStore) arm(gate, entered chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gate = gate
	s.entered = entered
	s.blocked = false
}

// disarmed 报告当前是否还会阻塞。
func (s *blockingStore) disarmed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gate == nil
}

// load 是 store.Load 的替身：先检查是否要阻塞，再转给真实 store。
func (s *blockingStore) load(real *device.CredentialStore) (device.Credentials, error) {
	s.mu.Lock()
	gate := s.gate
	entered := s.entered
	shouldBlock := gate != nil && !(s.blockOnce && s.blocked)
	if shouldBlock {
		s.blocked = true
	}
	s.mu.Unlock()

	if shouldBlock {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-gate
	}
	return real.Load()
}

// TestSupervisorShutdownWaitsForInFlightCredentialRead 验证 shutdown 必须等
// 正在进行的那一轮 supervisor 结束，且它不能在 runtime 锁释放后再 materialize。
//
// 用 channel barrier 卡住一次凭据读取：此时触发 shutdown，断言 shutdown
// 未返回；放行后才允许完成。
func TestSupervisorShutdownWaitsForInFlightCredentialRead(t *testing.T) {
	cfgRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)

	store, _ := useTestKeyringStore(t)
	proxy := &blockingStore{blockOnce: true}

	h := startServiceHarnessWithStore(t, func(real *device.CredentialStore) (device.Credentials, error) {
		return proxy.load(real)
	}, store)
	h.waitState(t, tray.ConnectionStateUnpaired)

	// 下一轮 supervisor 会被卡在凭据读取里。
	gate := make(chan struct{})
	entered := make(chan struct{}, 1)
	proxy.arm(gate, entered)

	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("supervisor 未进入被卡住的凭据读取")
	}

	done := make(chan error, 1)
	go func() { done <- h.shutdownByIPC() }()

	// Shutdown 响应会先写回（§5.1 要求），因此这里等的是「服务进程退出」。
	select {
	case err := <-h.done:
		h.exited = true
		t.Fatalf("in-flight supervisor 未结束时 service 不得退出：%v", err)
	case <-time.After(150 * time.Millisecond):
	}

	close(gate)

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Shutdown: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("放行后 Shutdown 未完成")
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
	waitForRuntimeLockReleased(t, h.stateDir)
}

// TestSupervisorStartRacingShutdownDoesNotPanic 验证 startSupervisor 与
// shutdown 并发时不会重复关闭 superviseDone，也不会在 shutdown 后启动工作。
func TestSupervisorStartRacingShutdownDoesNotPanic(t *testing.T) {
	cfgRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)

	store, _ := useTestKeyringStore(t)

	for attempt := 0; attempt < 20; attempt++ {
		svc := newDesktopService(store, device.DefaultStateDir(), nil, 10*time.Millisecond)

		started := make(chan struct{})
		done := make(chan struct{})
		go func() {
			close(started)
			svc.startSupervisor(context.Background())
			close(done)
		}()
		<-started

		shutdownDone := make(chan struct{})
		go func() {
			svc.drain()
			svc.releaseLocks()
			close(shutdownDone)
		}()

		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("第 %d 轮：startSupervisor 未返回", attempt)
		}
		select {
		case <-shutdownDone:
		case <-time.After(5 * time.Second):
			t.Fatalf("第 %d 轮：shutdown 未完成", attempt)
		}

		// shutdown 之后不得再启动 supervisor 工作：新的 startSupervisor
		// 必须立即返回且不改变 superviseDone 的状态。
		doneBefore := svc.superviseDone
		svc.startSupervisor(context.Background())
		select {
		case <-doneBefore:
		default:
			t.Fatalf("第 %d 轮：shutdown 后 startSupervisor 未立即结束", attempt)
		}
	}
}

// TestSupervisorDoesNotMaterializeAfterShutdownCompleted 验证 shutdown 完成
// 之后，supervisor 不会再 materialize 新的 runtime 或申请目录锁。
func TestSupervisorDoesNotMaterializeAfterShutdownCompleted(t *testing.T) {
	cfgRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)

	store, _ := useTestKeyringStore(t)
	proxy := &blockingStore{blockOnce: true}
	h := startServiceHarnessWithStore(t, func(real *device.CredentialStore) (device.Credentials, error) {
		return proxy.load(real)
	}, store)
	h.waitState(t, tray.ConnectionStateUnpaired)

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

	// shutdown 之后 supervisor 不得再申请目录锁。
	lock, err := dirlock.Acquire(h.stateDir, "dev-service-1", newTestWorkspace(t))
	if err != nil {
		t.Fatalf("shutdown 后不得有残留目录锁：%v", err)
	}
	_ = lock.Unlock()

	h.service.mu.Lock()
	runtimeAfter := h.service.runtime
	reloadsAfter := len(h.service.reloads)
	h.service.mu.Unlock()
	if runtimeAfter != nil {
		t.Fatal("shutdown 后不得存在新的 runtime")
	}

	// 再等两个轮询周期，确认确实没有迟到的 materialize。
	time.Sleep(h.service.interval * 3)
	h.service.mu.Lock()
	reloadsLater := len(h.service.reloads)
	h.service.mu.Unlock()
	if reloadsLater != reloadsAfter {
		t.Fatalf("shutdown 后仍发生了 %d 次 materialize", reloadsLater-reloadsAfter)
	}
}

var _ = context.Background
var _ = desktop.ServiceStatus{}
var _ stdsync.WaitGroup
