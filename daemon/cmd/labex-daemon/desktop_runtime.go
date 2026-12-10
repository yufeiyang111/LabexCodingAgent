package main

import (
	"context"
	"encoding/json"
	stdlog "log"
	stdsync "sync"
	"sync/atomic"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/dirlock"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/applier"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/transport"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

// pairedRuntime 是「已配对」状态下 credentials/config/bindings/目录锁/
// sync.Client/device.Channel 的唯一 owner。
//
// 它只负责把已有原语按顺序组装起来并保证对称清理：不复制 WSS、不复制文件
// 应用逻辑、不新增第二套状态。旧 run/run --tray/tray 走 executeDaemonRuntime，
// desktop-service 走 materialize，两者用的是同一批构造与收尾动作。
type pairedRuntime struct {
	credentials device.Credentials
	serverURL   string
	bindings    []sync.Binding
	dirLocks    *dirlock.LockSet
	syncClient  *sync.Client
	// runner 是接在 Channel 上的同步消息处理器；暴露给包内测试验证 Detach。
	runner  *syncRunner
	channel *device.Channel

	runCtx      context.Context
	cancel      context.CancelFunc
	channelDone chan struct{}
	channelErr  error
	// fatalDone 在启动时创建：Channel 退出后先关闭 channelDone，再执行
	// fatal 回调，最后关闭 fatalDone。close() 等它，才能保证「回调完成后
	// 旧运行时才算完全退出」。
	fatalDone   chan struct{}
	bgMu        stdsync.Mutex
	bgClosed    bool
	reconcileWg stdsync.WaitGroup

	// closeOnce 让重复收尾安全；unlockOnce 保证目录锁最多释放一次；closed 之后不再接受新同步工作。
	closeOnce  stdsync.Once
	unlockOnce stdsync.Once
	closed     atomic.Bool
}

// materializeOptions 是组装已配对运行时的输入。
type materializeOptions struct {
	store       *device.CredentialStore
	credentials device.Credentials
	serverURL   string
	stateDir    string
	cliBindings []string
	// bindings 非 nil 时直接使用，不再从配置文件解析。
	// 旧 runtime 入口需要先用绑定构建状态投影，因此由调用方解析一次后传入。
	bindings []sync.Binding
	hub      *tray.StateHub
	verbose  bool
	// onTimings 额外接收每页耗时回调；hub 存在时四段耗时总会累加进 hub，供统计落库。
	onTimings func(workspaceID string, timings sync.PhaseTimings, total time.Duration, files int)
	// trackWork 让每条 sync.* 消息处理都计入 service 的在途工作，
	// shutdown 会等它们全部结束才释放目录锁。
	trackWork func() (func(), bool)
	// onConnectionState 把 Channel 的权威连接态同步给调用方投影。
	onConnectionState func(state, detail string)
	// onChannelError 在 Channel 以不可恢复原因退出时调用（吊销 / 协议不兼容）。
	onChannelError func(error)
	// restartChannel 在响应超时后重建同一 runtime 的 Channel；测试可注入屏障。
	restartChannel func(context.Context, *pairedRuntime)
}

// materialize 按全有或全无组装已配对运行时，但不启动 Channel。
//
// 顺序固定：配置 → 绑定 → 目录锁 → sync.Client → Channel。任一步失败都
// 反序释放已取得的部分资源，绝不留下半初始化 Channel 或残留目录锁。
// 启动由调用方通过 start 完成，这样旧 runtime 入口与 desktop-service 可以
// 共享同一套装配，同时各自保留自己的运行循环。
func materialize(ctx context.Context, opts materializeOptions) (*pairedRuntime, *serviceStatusError) {
	bindings := opts.bindings
	if bindings == nil {
		config, err := device.LoadConfig("")
		if err != nil {
			return nil, &serviceStatusError{code: desktop.StatusErrorConfig, err: err}
		}
		resolved, err := resolveBindings(config, opts.cliBindings)
		if err != nil {
			return nil, &serviceStatusError{code: desktop.StatusErrorBindingConflict, err: err}
		}
		bindings = resolved
	}

	dirLocks, err := dirlock.AcquireAll(opts.stateDir, opts.credentials.DeviceID, toBindingRefs(bindings))
	if err != nil {
		return nil, &serviceStatusError{code: desktop.StatusErrorDirectoryLock, err: err}
	}

	rt := &pairedRuntime{
		credentials: opts.credentials,
		serverURL:   opts.serverURL,
		bindings:    bindings,
		dirLocks:    dirLocks,
	}
	cleanupOnError := func(statusErr *serviceStatusError) (*pairedRuntime, *serviceStatusError) {
		rt.close()
		return nil, statusErr
	}

	syncClient := sync.NewClient(sync.NewEngine(applier.DefaultLimits(), transport.DefaultTransportLimits()),
		opts.stateDir, bindings)
	if opts.hub != nil {
		syncClient.Observer = opts.hub
	}
	syncClient.Downloader = &transport.Downloader{DeviceID: opts.credentials.DeviceID}
	rt.syncClient = syncClient

	// OnTimings 每页回调一次：统计口径是「每次同步一行」，所以这里只累加到 hub，
	// 由终态生命周期事件合并落库；调用方自己的 onTimings 照常收到每页耗时。
	if opts.hub != nil || opts.onTimings != nil {
		hub, onTimings := opts.hub, opts.onTimings
		syncClient.OnTimings = func(workspaceID string, timings sync.PhaseTimings, total time.Duration, files int) {
			if hub != nil {
				hub.AccumulateSyncTimings(workspaceID, timings.Pulling, timings.Verifying,
					timings.Applying, timings.Journal, total)
			}
			if onTimings != nil {
				onTimings(workspaceID, timings, total, files)
			}
		}
	}

	runCtx, cancel := context.WithCancel(ctx)
	rt.runCtx = runCtx
	rt.cancel = cancel

	var channel *device.Channel
	channel, err = device.NewChannel(device.ChannelConfig{
		ServerURL:   opts.serverURL,
		Credentials: opts.credentials,
		OnStateChange: func(state, detail string) {
			var pendingCount int
			var pendingWS []string
			if channel != nil {
				pendingCount, pendingWS = channel.PendingWorkspaces()
			}
			if opts.hub != nil {
				opts.hub.SetConnectionState(state, detail, pendingCount, pendingWS)
			}
			if opts.onConnectionState != nil {
				opts.onConnectionState(state, detail)
			}
			// 只在对账真正开始时占位，避免空 pending 也起一个 goroutine。
			if state == device.StateConnected && len(bindings) > 0 && channel != nil &&
				(pendingCount > 0 || len(pendingWS) > 0) {
				rt.spawnBackground(func() {
					reconcilePending(runCtx, syncClient, bindings, pendingCount, pendingWS)
				})
			}
		},
		OnMessage: func(messageType string, payload json.RawMessage) {
			if opts.verbose {
				stdlog.Printf("← %s %s", messageType, truncate(string(payload), 200))
			}
		},
	})
	if err != nil {
		return cleanupOnError(&serviceStatusError{code: desktop.StatusErrorChannel, err: err})
	}
	rt.channel = channel

	runner := &syncRunner{client: syncClient, trackWork: opts.trackWork}
	channel.WithSyncRunner(runner)
	rt.runner = runner
	restartChannel := opts.restartChannel
	if restartChannel == nil {
		restartChannel = func(_ context.Context, runtime *pairedRuntime) {
			runtime.channel.DropConnection()
		}
	}
	observer := syncClient.Observer
	syncClient.Observer = sync.LifecycleObserverFunc(func(event sync.LifecycleEvent) {
		if observer != nil {
			observer.OnSyncEvent(event)
		}
		if event.Phase == sync.PhaseTimedOut {
			rt.spawnBackground(func() {
				restartChannel(rt.context(), rt)
			})
		}
	})
	return rt, nil
}

// start 在后台运行 Channel，并记录退出原因。
//
// 返回的 done 通道在 Channel 退出后关闭：清理时等它，而不是猜 goroutine
// 会不会自己退出。
//
// onChannelError 在 done 关闭之后才调用（回调可能走收尾逻辑，而收尾会等
// done，先回调会自锁）。close() 会再等 fatalDone，因此调用方可以确定
// 「回调完成后」这个运行时才算完全退出。
func (r *pairedRuntime) start(onChannelError func(error)) <-chan struct{} {
	r.channelDone = make(chan struct{})
	r.fatalDone = make(chan struct{})
	go func() {
		defer close(r.fatalDone)
		r.channelErr = r.channel.Run(r.context())
		close(r.channelDone)
		if onChannelError != nil && r.channelErr != nil {
			onChannelError(r.channelErr)
		}
	}()
	return r.channelDone
}

// context 返回运行期的派生 context，供 Channel 使用。
func (r *pairedRuntime) context() context.Context {
	if r.runCtx != nil {
		return r.runCtx
	}
	return context.Background()
}

// close 按与构造相反的顺序收尾：停止 Channel → 等在途对账 → 释放目录锁。
//
// 顺序不能反：先放锁再等写盘，会让另一个进程在文件仍被写时拿到同一个目录。
func (r *pairedRuntime) close() {
	if r == nil {
		return
	}
	r.closeOnce.Do(func() {
		r.markClosing()
		r.stopChannel()
		r.unlockDirs()
	})
}

// markClosing 标记运行时进入收尾态，拒绝后续新的同步工作。
func (r *pairedRuntime) markClosing() {
	if r == nil {
		return
	}
	r.closed.Store(true)
}

// spawnBackground 在受控门禁下启动后台任务，防止与关闭时的 Wait() 并发 Add。
func (r *pairedRuntime) spawnBackground(fn func()) {
	if r == nil || fn == nil {
		return
	}
	r.bgMu.Lock()
	if r.bgClosed || r.closed.Load() {
		r.bgMu.Unlock()
		return
	}
	r.reconcileWg.Add(1)
	r.bgMu.Unlock()
	go func() {
		defer r.reconcileWg.Done()
		fn()
	}()
}

// waitBackground 关闭后台派发门禁并等待已启动的后台任务退出。
func (r *pairedRuntime) waitBackground() {
	r.bgMu.Lock()
	r.bgClosed = true
	r.bgMu.Unlock()
	r.reconcileWg.Wait()
}

// stopChannel 停止 Channel 并等它退出（含 fatal 回调与在途对账），
// 但不释放目录锁。
//
// shutdown 用它把「停连接」与「放锁」分成两步：中间还要等在途同步/写盘。
func (r *pairedRuntime) stopChannel() {
	if r == nil {
		return
	}
	if r.cancel != nil {
		r.cancel()
	}
	if r.channel != nil {
		r.channel.Stop()
	}
	if r.channelDone != nil {
		<-r.channelDone
	}
	if r.fatalDone != nil {
		<-r.fatalDone
	}
	r.waitBackground()
}

// drainReconcile 取消运行期 context 并等待在途兜底对账完成，但不释放目录锁。
func (r *pairedRuntime) drainReconcile() {
	if r == nil {
		return
	}
	if r.cancel != nil {
		r.cancel()
	}
	r.waitBackground()
}

// releaseDirLocks 是「Channel 已经自行退出」或关机最后统一放锁时的收尾路径。
//
// 它不能等 channelDone：正常运行时调用方正是那条 Channel goroutine，关机时
// channel 已由 stopChannel 停完。其余顺序不变——先取消运行期 context、等在途对账，
// 再释放目录锁。
func (r *pairedRuntime) releaseDirLocks() {
	if r == nil {
		return
	}
	r.closeOnce.Do(func() {
		r.markClosing()
		r.drainReconcile()
		r.unlockDirs()
	})
}

// unlockDirs 释放目录锁；由 unlockOnce 保证幂等可重复调用。
func (r *pairedRuntime) unlockDirs() {
	if r == nil {
		return
	}
	r.unlockOnce.Do(func() {
		if r.dirLocks == nil {
			return
		}
		if err := r.dirLocks.Unlock(); err != nil {
			stdlog.Printf("[sync] 释放目录锁失败：%v", err)
		}
		r.dirLocks = nil
	})
}
