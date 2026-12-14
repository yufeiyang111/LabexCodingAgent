package main

import (
	"context"
	"errors"
	stdsync "sync"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/account"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

const (
	// credentialPollInterval 是 supervisor 重新读取 CredentialStore 的间隔。
	//
	// pair/unpair 只写系统凭据库，没有事件通知；靠这个周期发现变化。首版上限
	// 2 秒（设计 §3.1），刻意只在这里定义一次，不在别处重复这个数字。
	credentialPollInterval = 2 * time.Second
)

// servicePhase 是 service 的顶层生命周期阶段。
type servicePhase int

const (
	// servicePhaseUnpaired 表示没有凭据，等待 CLI pair。
	servicePhaseUnpaired servicePhase = iota
	// servicePhaseRunning 表示已配对且同步运行时已就绪。
	servicePhaseRunning
	// servicePhaseError 表示可恢复错误，下一轮 supervisor 会重试。
	servicePhaseError
	// servicePhaseTerminal 表示不可恢复终态：同一份凭据不得再次建立 Channel。
	//
	// revoked 与 protocol 都落在这里。只有凭据真的变了，或 service 重启
	// （例如升级后重跑），才允许再次尝试。
	servicePhaseTerminal
)

// credentialIdentity 用来判断凭据是否真的变了。
//
// 只比较身份字段：refresh token 轮换但设备身份不变时不需要重建连接，
// 否则每次 keyring 读回略作变化的条目都会重连。
type credentialIdentity struct {
	DeviceID  string
	ServerURL string
}

func identityOf(creds device.Credentials) credentialIdentity {
	return credentialIdentity{DeviceID: creds.DeviceID, ServerURL: creds.ServerURL}
}

// desktopService 是 desktop-service 的唯一后台 owner。
//
// 它持有 runtime 锁，并在「未配对 / 已配对运行 / 可恢复错误」之间切换。
// 凭据、配置、绑定、目录锁、sync.Client 与 device.Channel 的生命周期全部
// 收敛在 pairedRuntime 里；本结构只负责决定何时 materialize / close。
type desktopService struct {
	store    *device.CredentialStore
	account  *account.Service
	projects *tray.CloudProjectManager
	endpoint string
	stateDir string
	hub      *tray.StateHub
	sessions *tray.UISessionManager
	// stats 是累计统计库；nil 表示统计不可用。
	stats *tray.StatsStore
	// openWindow 是窗口 host 打开动作；G2 仍为 nil。
	openWindow func() error
	// interval 是 supervisor 轮询间隔；测试可缩短。
	interval time.Duration
	// cliBindings 来自 --bind，仅旧 runtime 入口使用；service 恒为空。
	cliBindings []string
	// loadCredentials 读取凭据；默认走 store.Load。
	// 测试用它注入可控屏障，验证 supervisor 生命周期与 shutdown 的 join。
	loadCredentials func() (device.Credentials, error)
	// superviseDone 在整个 supervisor 生命周期（首轮 + ticker 循环）结束后关闭。
	superviseDone     chan struct{}
	superviseOnceDone stdsync.Once
	// beforeFatalHook 仅供包内确定性测试在 fatal 回调中途插入 barrier；
	// 生产路径恒为 nil。
	beforeFatalHook func()
	// restartChannelHook 仅供包内确定性测试在超时触发 DropConnection 前插入 barrier；
	// 生产路径恒为 nil。
	restartChannelHook func(context.Context, *pairedRuntime)

	mu      stdsync.Mutex
	phase   servicePhase
	status  desktop.ServiceStatus
	runtime *pairedRuntime
	// reloads 记录真正发生的运行时重建次数，用于验证凭据未变时不重建。
	reloads []time.Time
	// lastErrorCode 用于抑制同一错误的重复日志。
	lastErrorCode string
	// terminalIdentity 记录进入终态时的凭据身份：同一身份不再重试。
	terminalIdentity credentialIdentity
	// activeWork 跟踪在途同步工作，shutdown 需要等它收尾。
	workWg stdsync.WaitGroup
	// fatalWg 跟踪已经进入执行期的 onChannelFatal 回调，drain 需要等它收尾。
	fatalWg stdsync.WaitGroup
	// stopping 由 stopAccepting 置位，此后拒绝新的同步与启动工作。
	stopping bool
	// supervisorCancel 停掉 supervisor 循环。
	supervisorCancel context.CancelFunc
	// drainedRuntimes 保存已进入关机流程、等待 HTTP/IPC 关闭后统一释放的运行时。
	drainedRuntimes []*pairedRuntime
	// drainOnce / drainDone 保证排空只执行一次，并发调用会等到排空真正完成。
	drainOnce stdsync.Once
	drainDone chan struct{}
	// releaseOnce 保证目录锁只释放一次。
	releaseOnce stdsync.Once
}

// newDesktopService 构造 service。它不取得锁、不监听 IPC。
func newDesktopService(store *device.CredentialStore, stateDir string, openWindow func() error, interval time.Duration) *desktopService {
	if interval <= 0 {
		interval = credentialPollInterval
	}
	var accountBackend device.SecretBackend
	if store != nil {
		accountBackend = store.Backend
	}
	accountSvc := account.NewService(&account.Store{Backend: accountBackend, StateDir: stateDir}, nil)
	return &desktopService{
		store:         store,
		account:       accountSvc,
		projects:      tray.NewCloudProjectManager(stateDir, accountSvc, nil),
		endpoint:      desktop.Endpoint(stateDir),
		stateDir:      stateDir,
		sessions:      tray.NewUISessionManager(tray.UISessionConfig{}),
		openWindow:    openWindow,
		interval:      interval,
		drainDone:     make(chan struct{}),
		superviseDone: make(chan struct{}),
		status: desktop.ServiceStatus{
			DaemonVersion:       device.EffectiveDaemonVersion(),
			WindowHostAvailable: openWindow != nil,
			// 启动瞬间还没有成功读过凭据：Paired=false 且 PairedKnown=false，
			// 明确表示「暂时无法确认」，不是「未配对」。它也不是 connecting：
			// 连接阶段要等凭据读到之后才开始。
			Paired:          false,
			PairedKnown:     false,
			ConnectionState: tray.ConnectionStateUnknown,
		},
	}
}

// setHub 挂上只读状态投影中心（G2 只有 loopback 只读页面）。
func (s *desktopService) setHub(hub *tray.StateHub) {
	s.mu.Lock()
	s.hub = hub
	s.mu.Unlock()
}

// setStats 挂上累计统计库；nil 表示统计不可用（/api/stats 返回 stats_unavailable）。
func (s *desktopService) setStats(stats *tray.StatsStore) {
	s.mu.Lock()
	s.stats = stats
	s.mu.Unlock()
}

// Status 返回当前脱敏状态，供 IPC service_status 使用。
func (s *desktopService) Status() desktop.ServiceStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	status := s.status
	status.PID = currentPID()
	return status
}

// startSupervisor 启动 supervisor 生命周期：一次同步的首轮 + ticker 轮询。
//
// superviseDone 在两者都结束后关闭，shutdown 通过它 join 整个生命周期。
// 首轮放在这个 goroutine 里而不是调用方同步执行：否则 startSupervisor 本身
// 会阻塞，shutdown 无法与「首轮仍在跑」并发。
func (s *desktopService) startSupervisor(parent context.Context) {
	ctx, cancel := context.WithCancel(parent)

	s.mu.Lock()
	if s.stopping {
		// shutdown 已经完成：不得再启动任何一轮 supervisor 工作。
		s.mu.Unlock()
		cancel()
		s.finishSupervisor()
		return
	}
	s.supervisorCancel = cancel
	s.mu.Unlock()

	go func() {
		defer s.finishSupervisor()
		// 首轮与后续周期用同一条代码路径，避免两套状态机各自演化。
		s.superviseOnce(ctx)
		ticker := time.NewTicker(s.interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.superviseOnce(ctx)
			}
		}
	}()
}

// finishSupervisor 关闭 superviseDone，且只关闭一次。
//
// startSupervisor 与 stopAccepting 可能并发：后者可能先把 stopping 置位，
// 前者随后走「不再启动」分支，两条路径都会走到这里。
func (s *desktopService) finishSupervisor() {
	s.superviseOnceDone.Do(func() { close(s.superviseDone) })
}

// load 读取凭据，默认走 CredentialStore。
func (s *desktopService) load() (device.Credentials, error) {
	if s.loadCredentials != nil {
		return s.loadCredentials()
	}
	return s.store.Load()
}

// superviseOnce 重新读取凭据并按需切换运行时。
//
// 进入与退出都在同一把锁下检查 stopping：shutdown 先把 stopping 置位再
// 等待 superviseDone，因此「本轮已开始」与「shutdown 已开始」不可能同时被
// 漏判——已开始的轮次会被 join，未开始的轮次不会再开始。
func (s *desktopService) superviseOnce(ctx context.Context) {
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()

	credentials, err := s.load()
	switch {
	case errors.Is(err, device.ErrNoCredentials):
		s.dropToUnpaired()
		return
	case err != nil:
		// 凭据库真实错误：保持 service 在线，显示可恢复错误，
		// 不能清除凭据、也不能释放成「未配对」假状态。
		s.setError(statusError(desktop.StatusErrorCredentialStore, err))
		return
	}

	s.applyCredentials(ctx, credentials)
}

// applyCredentials 在凭据变化时重建运行时；身份未变且健康时原样保留。
func (s *desktopService) applyCredentials(ctx context.Context, credentials device.Credentials) {
	serverURL := credentials.ServerURL

	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return
	}
	current := s.runtime
	healthy := s.phase == servicePhaseRunning
	terminal := s.phase == servicePhaseTerminal
	terminalIdentity := s.terminalIdentity
	s.mu.Unlock()

	// 终态：同一份凭据绝不再建立 Channel。只有凭据身份变了才重新尝试。
	if terminal && terminalIdentity == identityOf(credentials) {
		return
	}

	// 只有「同一个运行时仍然健康」才跳过；错误态下同一份凭据也要重试，
	// 因为上一次失败可能是目录锁或网络暂时不可用。
	if current != nil && healthy &&
		identityOf(current.credentials) == identityOf(credentials) &&
		current.serverURL == serverURL {
		return
	}

	// 先彻底收尾旧运行时（含等待在途写盘），再构造新的。
	s.closeRuntime()

	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()

	// rt 由闭包捕获：fatal 回调必须绑定它所属的运行时，
	// 迟到的旧回调会被 onChannelFatal 识别为过期并丢弃。
	var rt *pairedRuntime
	var statusErr *serviceStatusError
	s.mu.Lock()
	restartHook := s.restartChannelHook
	s.mu.Unlock()

	rt, statusErr = materialize(ctx, materializeOptions{
		store:       s.store,
		credentials: credentials,
		serverURL:   serverURL,
		stateDir:    s.stateDir,
		hub:         s.hub,
		trackWork:   s.trackWork,
		onConnectionState: func(state, detail string) {
			s.onConnectionState(state, detail)
		},
		onChannelError: func(channelErr error) {
			s.onChannelFatal(rt, channelErr)
		},
		restartChannel: restartHook,
	})
	if statusErr != nil {
		s.setError(statusErr)
		return
	}

	s.mu.Lock()
	if s.stopping {
		// 关机过程中刚完成 materialize：不得在此提前释放目录锁，
		// 先登记到 drainedRuntimes，再停通道，由 releaseLocks 在 HTTP/IPC 关闭后统一释放。
		s.deferRuntimeLocked(rt)
		s.mu.Unlock()
		rt.markClosing()
		rt.stopChannel()
		return
	}
	s.runtime = rt
	s.phase = servicePhaseRunning
	s.terminalIdentity = credentialIdentity{}
	s.reloads = append(s.reloads, time.Now())
	s.lastErrorCode = ""
	s.status.Paired = true
	s.status.PairedKnown = true
	s.status.CredentialRefreshFailed = false
	s.status.ConnectionState = tray.ConnectionStateConnecting
	s.status.ErrorCode = ""
	s.status.ErrorMessage = ""
	s.mu.Unlock()

	rt.start(func(channelErr error) { s.onChannelFatal(rt, channelErr) })

	if s.hub != nil {
		s.hub.RefreshFromSources()
	}
}
