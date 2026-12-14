package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	stdsync "sync"
	"syscall"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

const (
	// launcherReadyTimeout 是 launcher 等待新建 service 就绪的上限。
	//
	// 就绪以一次成功的 ServiceStatus 往返为准，不使用固定 sleep：
	// sleep 猜不准启动耗时，猜短了会把「还没监听」误判成「service 不可用」。
	launcherReadyTimeout = 10 * time.Second
	// launcherReadyInterval 是等待 service 就绪时的轮询间隔。
	launcherReadyInterval = 50 * time.Millisecond
	// launcherRequestTimeout 是单次 IPC 请求的超时。
	launcherRequestTimeout = 5 * time.Second
	// serviceExitTimeout 是等待自建子进程退出、runtime 锁释放的上限。
	//
	// IPC 端点不可连接不等于进程退出，进程退出也不等于 runtime 锁已释放；
	// 三者都成立才允许 launcher 返回。
	serviceExitTimeout = 10 * time.Second
	// launcherSupersededGrace 是「自己的子进程已退出后，再等别的 service 应答」
	// 的有界窗口。
	//
	// 两个 launcher 同时启动时只有一个能拿到 runtime 锁，另一个的子进程会
	// 立刻退出；此时胜出者可能还在监听建立阶段，直接判失败会误报。
	launcherSupersededGrace = 3 * time.Second
)

// desktopUIServer 是本地只读 HTTP UI 服务的最小控制接口。
type desktopUIServer interface {
	URL() string
	Shutdown(context.Context) error
}

// desktopServiceOptions 是 desktop-service 的可注入部分。
//
// 生产路径只用零值（G2 仍没有窗口 host）；测试用它验证 service 真实生命周期，
// 而不是手工复制一份监听与收尾逻辑。
type desktopServiceOptions struct {
	// openWindow 是窗口 host 的打开动作；nil 表示当前没有可用 host。
	openWindow func() error
	// uiHostFactory 覆盖平台 UI 宿主子进程创建器，用于确定性单测或宿主接管。
	uiHostFactory uiHostProcessFactory
	// enablePlatformHost 允许在当前平台宿主二进制可用时自动启用 UI host。
	enablePlatformHost bool
	// trayHost 覆盖桌面服务的系统托盘宿主；nil 时在 enablePlatformTray 下使用平台托盘。
	trayHost tray.Host
	// enablePlatformTray 允许在支持的平台随 desktop-service 运行系统托盘。
	enablePlatformTray bool
	// store 是凭据库；nil 时用进程默认凭据库。
	store *device.CredentialStore
	// interval 是 supervisor 轮询间隔；0 表示用 credentialPollInterval。
	interval time.Duration
	// onService 在 service 组装完成后回调，供测试观察内部状态。
	onService func(*desktopService)
	// onStatusHub 在只读状态投影建立后回调。
	onStatusHub func(*tray.StateHub, string)
	// listenIPC 覆盖本机 IPC 服务端创建；nil 时用 desktop.NewServer。
	listenIPC func(endpoint string, handlers desktop.Handlers) (*desktop.Server, error)
	// startUI 覆盖只读状态页服务创建；nil 时用 tray.StartUIServerWithOptions。
	startUI func(*tray.StateHub) (desktopUIServer, error)
	// startUIWithOptions 覆盖带会话与动作选项的本地 UI 服务创建；供需要 barrier 的测试使用。
	startUIWithOptions func(*tray.StateHub, tray.UIServerOptions) (desktopUIServer, error)
	// uiSessions 覆盖默认的 UI 会话管理器，用于确定性时钟或撤销测试。
	uiSessions *tray.UISessionManager
	// onBeforeRuntimeUnlock 在释放目录锁之后、释放 runtime 锁之前调用。
	onBeforeRuntimeUnlock func()
}

// runDesktopService 启动 desktop-service：runtime 锁 + 本机 IPC + HTTP 动作接口 + 凭据 supervisor。
func runDesktopService(args []string) error {
	return runDesktopServiceWithOptions(context.Background(), args, desktopServiceOptions{
		enablePlatformHost: true,
		enablePlatformTray: true,
	})
}

func runDesktopServiceWithContext(parentCtx context.Context, args []string) error {
	return runDesktopServiceWithOptions(parentCtx, args, desktopServiceOptions{})
}

func runDesktopServiceWithOptions(parentCtx context.Context, args []string, opts desktopServiceOptions) (err error) {
	flags := flag.NewFlagSet("desktop-service", flag.ContinueOnError)
	stateDirFlag := flags.String("state-dir", "", "状态目录（config/journal/locks/ui-profile）；空则用默认位置")
	if err := flags.Parse(args); err != nil {
		return err
	}

	stateDir, err := daemonStateDir(*stateDirFlag)
	if err != nil {
		return err
	}
	// 先取 runtime 锁再监听 IPC：两个 service 同时可达比直接拒绝更糟。
	runtimeLock, err := acquireDaemonRuntimeLock(stateDir)
	if err != nil {
		return err
	}
	// runtime 锁必须最后释放：在此之前所有 goroutine、写盘与目录锁都要收尾。
	defer func() { _ = runtimeLock.Unlock() }()

	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := signal.NotifyContext(parentCtx, os.Interrupt, syscall.SIGTERM)
	defer cancel()

	store := opts.store
	if store == nil {
		store = openCredentialStore()
	}
	service := newDesktopService(store, stateDir, opts.openWindow, opts.interval)
	tray.CleanupCloudProjectTemps(stateDir)
	if opts.uiSessions != nil {
		service.sessions = opts.uiSessions
	}
	shutdown := make(chan struct{})

	// 只读状态投影：未配对也是真实状态，不伪造凭据或项目。
	hub := buildServiceStateHub(store, stateDir)
	service.setHub(hub)
	// 统计是观测数据：打不开只记日志，不阻断后台服务与同步。
	if statsStore, statsErr := tray.OpenStatsStore(filepath.Join(stateDir, tray.StatsDBFileName)); statsErr != nil {
		logStatusError("打开同步统计库失败", statsErr)
	} else {
		hub.AttachStats(statsStore)
		service.setStats(statsStore)
		defer func() { _ = statsStore.Close() }()
	}
	if opts.onStatusHub != nil {
		opts.onStatusHub(hub, "")
	}
	if opts.onService != nil {
		opts.onService(service)
	}

	openWindowHandler := func() error {
		return service.handleOpenWindow(ctx)
	}

	var shutdownOnce stdsync.Once
	handlers := desktop.Handlers{
		OpenWindow: openWindowHandler,
		Status:     service.Status,
		// 在写出 Shutdown 成功响应前同步禁止新同步工作与只读 UI 请求，
		// 确保客户端收到响应的那一刻起就不会再启动新工作。
		StopAccepting: service.stopAccepting,
		// Shutdown 在完整响应写出后触发，唤醒主循环执行有序排空、关闭
		// HTTP/IPC 并最后释放锁，避免提前关连接导致响应被截断。
		Shutdown: func() {
			shutdownOnce.Do(func() { close(shutdown) })
		},
	}
	listenIPC := opts.listenIPC
	if listenIPC == nil {
		listenIPC = desktop.NewServer
	}
	server, err := listenIPC(desktop.Endpoint(stateDir), handlers)
	if err != nil {
		return fmt.Errorf("无法启动本机 IPC 服务：%w", err)
	}

	uiOpts := service.uiServerOptions(func() {
		shutdownOnce.Do(func() { close(shutdown) })
	})
	var uiServer desktopUIServer
	var uiErr error
	switch {
	case opts.startUIWithOptions != nil:
		uiServer, uiErr = opts.startUIWithOptions(hub, uiOpts)
	case opts.startUI != nil:
		uiServer, uiErr = opts.startUI(hub)
	default:
		var realUI *tray.UIServer
		realUI, uiErr = tray.StartUIServerWithOptions(hub, uiOpts)
		if uiErr == nil {
			uiServer = realUI
		}
	}
	if uiErr != nil {
		// 只读状态页不可用不应阻断后台服务：IPC 与同步仍然可用。
		logStatusError("启动本地只读状态页失败", uiErr)
	} else if uiServer != nil {
		hub.SetDashboardURL(uiServer.URL())
	}
	// cleanup 开始后只读页面不再接受新请求；它仍可读到当前快照。
	hub.SetAcceptingRequests(true)

	var hostManager *uiHostManager
	if opts.openWindow != nil {
		service.configureOpenWindow(opts.openWindow)
	} else if uiServer != nil {
		var factory uiHostProcessFactory
		switch {
		case opts.uiHostFactory != nil:
			factory = opts.uiHostFactory
		case opts.enablePlatformHost && uiHostBinaryAvailable():
			factory = newPlatformUIHostProcessFactory()
		}
		if factory != nil {
			hostManager = newUIHostManager(service.sessions, uiServer.URL(), factory)
			service.configureOpenWindow(func() error {
				openCtx, openCancel := context.WithTimeout(ctx, uiHostStartupTimeout+uiHostCommandTimeout)
				defer openCancel()
				return hostManager.Open(openCtx)
			})
		}
	}

	var trayCancel context.CancelFunc
	var trayDone chan struct{}
	activeTrayHost := opts.trayHost
	if activeTrayHost == nil && opts.enablePlatformTray && tray.PlatformSupportsNativeTray() {
		activeTrayHost = openTrayHost(false)
	}
	if activeTrayHost != nil {
		trayCtx, tCancel := context.WithCancel(context.Background())
		trayCancel = tCancel
		trayDone = make(chan struct{})
		trayCtrl := tray.NewController(tray.ControllerConfig{
			Hub:           hub,
			RunCtx:        ctx,
			RunSync:       service.triggerSyncFromUI,
			OpenDashboard: openWindowHandler,
			OnQuit: func() {
				service.stopAccepting()
				shutdownOnce.Do(func() { close(shutdown) })
			},
		})
		go func() {
			defer close(trayDone)
			if trayErr := activeTrayHost.Run(trayCtx, hub, trayCtrl); trayErr != nil && trayCtx.Err() == nil {
				logStatusError("桌面托盘未运行", trayErr)
			}
		}()
	}

	serveErr := make(chan error, 1)
	go func() { serveErr <- server.Serve() }()

	// supervisor 在 IPC 就绪后启动：即使第一轮加载失败，端点也已可查询。
	service.startSupervisor(ctx)
	go service.verifyAccountOnStartup(ctx)

	fmt.Printf("desktop-service 已就绪（%s）\n", server.Endpoint())
	var exitErr error
	select {
	case <-ctx.Done():
	case <-shutdown:
	case serveResult := <-serveErr:
		exitErr = serveResult
	}

	// §5.1 顺序：
	// 1. 立即禁止新的同步工作、只读 UI 请求（503）与新 IPC 启动工作；
	// 2. 取消并 join supervisor，停 Channel（含 fatal/Detach/reconcile），
	//    等在途 sync apply/写盘收尾（此时目录锁与 runtime 锁仍持有）；
	// 3. 关闭 HTTP 与 IPC 并等待各自 Serve/Shutdown 完成；
	// 4. 释放 workspace 目录锁；
	// 5. 函数返回前由 defer 释放 daemon runtime 锁。
	server.StopAccepting()
	service.drain()

	if hostManager != nil {
		_ = hostManager.Close()
	}
	if trayCancel != nil {
		trayCancel()
		<-trayDone
	}

	if uiServer != nil {
		_ = uiServer.Shutdown(newShutdownContext())
	}
	_ = server.Close()
	server.Wait()

	service.releaseLocks()
	if opts.onBeforeRuntimeUnlock != nil {
		opts.onBeforeRuntimeUnlock()
	}
	return exitErr
}

// newShutdownContext 返回本地 HTTP 服务的优雅关闭超时 context。
func newShutdownContext() context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), tray.DefaultHTTPShutdownTimeout)
	// 超时后由 context 自身触发取消；正常返回时立刻释放计时器。
	context.AfterFunc(ctx, cancel)
	return ctx
}
