package main

import (
	"context"
	"errors"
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
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

// openTrayHost 是托盘宿主的唯一注入点；测试可替换为无图形依赖替身。
var openTrayHost = func(openOnStart bool) tray.Host {
	return tray.NewDefaultHost(openOnStart)
}

// newTrayUIHostFactory 是 legacy tray / run --tray 的窗口宿主创建注入点。
var newTrayUIHostFactory = newPlatformUIHostProcessFactory

type daemonRunOptions struct {
	serverURL   string
	verbose     bool
	bindFlags   []string
	withTray    bool
	openOnStart bool
}

func parseRunFlags(cmdName string, args []string, forceTray bool) (daemonRunOptions, error) {
	flags := flag.NewFlagSet(cmdName, flag.ContinueOnError)
	server := flags.String("server", "", "覆盖配置里的云端地址")
	verbose := flags.Bool("verbose", false, "打印每条收到的消息类型")
	var trayFlag *bool
	if !forceTray {
		trayFlag = flags.Bool("tray", false, "启动系统托盘（Windows）与本地只读状态面板")
	}
	openFlag := flags.Bool("open", false, "启动托盘/本地 UI 时自动在浏览器打开状态面板")
	var bindFlags stringSliceFlag
	flags.Var(&bindFlags, "bind", "临时绑定 workspace 到本地目录，格式 42=D:\\work\\proj（可重复）")
	if err := flags.Parse(args); err != nil {
		return daemonRunOptions{}, err
	}
	withTray := forceTray
	if trayFlag != nil {
		withTray = *trayFlag
	}
	return daemonRunOptions{
		serverURL:   *server,
		verbose:     *verbose,
		bindFlags:   bindFlags,
		withTray:    withTray,
		openOnStart: *openFlag,
	}, nil
}

// runTray 启动系统托盘（Windows）与本地只读状态面板，并与连接/同步生命周期联动。
func runTray(args []string) error {
	return runTrayWithContext(context.Background(), args)
}

func runTrayWithContext(parentCtx context.Context, args []string) error {
	opts, err := parseRunFlags("tray", args, true)
	if err != nil {
		return err
	}
	return executeDaemonRuntime(parentCtx, opts)
}

func executeDaemonRuntime(parentCtx context.Context, opts daemonRunOptions) error {
	if opts.withTray {
		if err := tray.EnsurePlatformSupported(); err != nil {
			return err
		}
	}

	store := openCredentialStore()
	credentials, err := store.Load()
	if err != nil {
		if errors.Is(err, device.ErrNoCredentials) {
			return errors.New("本机尚未配对，请先运行 labex-daemon pair")
		}
		return err
	}
	serverURL := opts.serverURL
	if serverURL == "" {
		serverURL = credentials.ServerURL
	}
	if serverURL == "" {
		return errors.New("没有云端地址：请用 --server 指定，或重新配对")
	}

	config, err := device.LoadConfig("")
	if err != nil {
		return err
	}
	bindings, err := resolveBindings(config, opts.bindFlags)
	if err != nil {
		return err
	}
	stateDir, err := daemonStateDir("")
	if err != nil {
		return err
	}
	// daemon-wide 单实例：run、run --tray、tray 与 desktop-service 共用这把锁。
	runtimeLock, err := acquireDaemonRuntimeLock(stateDir)
	if err != nil {
		return err
	}
	defer func() {
		_ = runtimeLock.Unlock()
	}()

	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := signal.NotifyContext(parentCtx, os.Interrupt, syscall.SIGTERM)
	defer cancel()

	var hub *tray.StateHub
	var statsStore *tray.StatsStore
	if opts.withTray {
		hub = buildTrayStateHub(store, credentials, serverURL, stateDir, bindings)
		// 统计是观测数据：打不开只提示，不阻断托盘与同步。
		if opened, statsErr := tray.OpenStatsStore(filepath.Join(stateDir, tray.StatsDBFileName)); statsErr != nil {
			fmt.Printf("打开同步统计库失败：%v\n", statsErr)
		} else {
			statsStore = opened
			hub.AttachStats(statsStore)
			defer func() { _ = statsStore.Close() }()
		}
	}

	// 与 desktop-service 共用同一套装配：目录锁 → sync.Client → Channel。
	// 差别只在旧入口在配对后才启动，且用自己的连接打印与退出语义。
	runtime, statusErr := materialize(ctx, materializeOptions{
		store:       store,
		credentials: credentials,
		serverURL:   serverURL,
		stateDir:    stateDir,
		bindings:    bindings,
		hub:         hub,
		verbose:     opts.verbose,
		onTimings: func(workspaceID string, timings sync.PhaseTimings, total time.Duration, files int) {
			fmt.Printf("[%s] %s\n", time.Now().Format("15:04:05"),
				sync.TimingsLine(workspaceID, files, timings, total))
		},
		onConnectionState: func(state, detail string) {
			fmt.Printf("[%s] %s %s\n", time.Now().Format("15:04:05"), state, detail)
		},
	})
	if statusErr != nil {
		return statusErr
	}
	// 先等兜底对账收尾，再让 runtime.close 释放目录锁，避免锁释放后仍在写盘。
	defer runtime.close()

	channel := runtime.channel
	syncClient := runtime.syncClient

	fmt.Printf("连接 %s（设备 %s）…\n", serverURL, credentials.DeviceID)
	if len(bindings) == 0 {
		fmt.Println("提示：尚未绑定本地目录，收到同步通知时会被拒绝。用 --bind 42=D:\\work\\proj 绑定。")
	}

	var runErr error
	if !opts.withTray {
		runErr = channel.Run(ctx)
	} else {
		runErr = runChannelWithTray(ctx, cancel, channel, hub, statsStore, syncClient, bindings, opts.openOnStart)
	}

	// 先中止并等待兜底对账协程收尾，再让 defer runtime.close() 释放目录锁。
	cancel()
	runtime.waitBackground()

	return finalizeDaemonExit(store, runErr)
}

func runChannelWithTray(ctx context.Context, cancel context.CancelFunc, channel *device.Channel,
	hub *tray.StateHub, stats *tray.StatsStore, syncClient *sync.Client, bindings []sync.Binding, openOnStart bool) error {
	sessions := tray.NewUISessionManager(tray.UISessionConfig{})
	defer sessions.Close()

	factory := newTrayUIHostFactory()
	hostUnavailable := factory == nil

	var hostMu stdsync.Mutex
	var hostManager *uiHostManager
	defer func() {
		hostMu.Lock()
		mgr := hostManager
		hostManager = nil
		hostMu.Unlock()
		if mgr != nil {
			_ = mgr.Close()
		}
	}()

	var openDashboard func() error
	if !hostUnavailable {
		openDashboard = func() error {
			hostMu.Lock()
			mgr := hostManager
			hostMu.Unlock()
			if mgr == nil {
				return desktop.ErrWindowHostUnavailable
			}
			openCtx, openCancel := context.WithTimeout(ctx, uiHostStartupTimeout+uiHostCommandTimeout)
			defer openCancel()
			return mgr.Open(openCtx)
		}
	}

	ctrl := tray.NewController(tray.ControllerConfig{
		Hub:    hub,
		RunCtx: ctx,
		RunSync: func(syncCtx context.Context) error {
			return pullAllBindings(syncCtx, syncClient, bindings)
		},
		OpenDashboard: openDashboard,
		OnQuit:        cancel,
	})

	channelErrCh := make(chan error, 1)
	go func() {
		err := channel.Run(ctx)
		if errors.Is(err, device.ErrDeviceRevoked) {
			hub.SetConnectionState(device.StateRevoked, err.Error(), 0, nil)
		} else if errors.Is(err, device.ErrProtocolOutOfRange) {
			hub.SetConnectionState(device.StateProtocol, err.Error(), 0, nil)
		}
		cancel()
		channelErrCh <- err
	}()

	trayRunner := &tray.Runner{
		Host: openTrayHost(openOnStart),
		UIOptions: &tray.UIServerOptions{
			Port:     tray.DefaultUIPort,
			Sessions: sessions,
			Stats:    stats,
			OnSync: func(syncCtx context.Context) error {
				callCtx, callCancel := context.WithTimeout(syncCtx, sync.Timeout)
				defer callCancel()
				if err := pullAllBindings(callCtx, syncClient, bindings); err != nil {
					return mapPullError(err, desktop.ServiceStatus{ConnectionState: hub.Snapshot().ConnectionState})
				}
				return nil
			},
		},
		OnUIReady: func(uiURL string) error {
			if hostUnavailable {
				return nil
			}
			hostMu.Lock()
			hostManager = newUIHostManager(sessions, uiURL, factory, tray.CapabilitySync)
			hostMu.Unlock()
			return nil
		},
	}
	trayErr := trayRunner.Run(ctx, hub, ctrl)
	hostMu.Lock()
	mgr := hostManager
	hostManager = nil
	hostMu.Unlock()
	if mgr != nil {
		_ = mgr.Close()
	}
	sessions.Close()
	cancel()
	ctrl.WaitSync()
	channelErr := <-channelErrCh

	if channelErr != nil {
		return channelErr
	}
	return trayErr
}

func buildTrayStateHub(store *device.CredentialStore, creds device.Credentials,
	serverURL, stateDir string, bindings []sync.Binding) *tray.StateHub {
	credLoc := store.Location()
	return tray.NewStateHub(tray.AuthoritativeSources{
		DaemonVersion: device.EffectiveDaemonVersion(),
		StateDir:      stateDir,
		ConfigPath:    device.DefaultConfigPath(),
		TraySupported: tray.PlatformSupportsNativeTray(),
		ReadIdentity: func() tray.IdentitySnapshot {
			return tray.IdentitySnapshot{
				Paired:             true,
				CredentialLocation: credLoc,
				DeviceID:           creds.DeviceID,
				DeviceName:         creds.DeviceName,
				ServerURL:          serverURL,
			}
		},
		ReadBindings: func() ([]tray.BindingStatus, error) {
			// 只遍历云端绑定：config.LocalFolders 是工作台自己的本地文件夹，
			// 绝不能进同步路径（workspace_roots.go 里的负数 id 只给工作台用）。
			out := make([]tray.BindingStatus, 0, len(bindings))
			for _, b := range bindings {
				cur, err := sync.ReadWorkspaceCursor(stateDir, b.ProjectID)
				item := tray.BindingStatus{
					ProjectID: b.ProjectID,
					LocalPath: b.LocalPath,
					Cursor:    cur,
				}
				if err != nil {
					item.CursorError = err.Error()
				}
				out = append(out, item)
			}
			return out, nil
		},
	})
}

func pullAllBindings(ctx context.Context, client *sync.Client, bindings []sync.Binding) error {
	if len(bindings) == 0 {
		return sync.ErrNoBindings
	}
	return client.PullAll(ctx)
}

func finalizeDaemonExit(store *device.CredentialStore, runErr error) error {
	// 吊销与协议不兼容是"需要用户动作"的终态，不能静默退出。
	if errors.Is(runErr, device.ErrDeviceRevoked) {
		if err := store.Clear(); err != nil {
			return fmt.Errorf("设备已被吊销，但清除本地凭据失败：%w。请检查系统凭据库，并在凭据管理器中手动删除该设备条目", err)
		}
		return errors.New("设备已被吊销，本地凭据已清除。请重新配对")
	}
	if errors.Is(runErr, device.ErrProtocolOutOfRange) {
		return errors.New("协议版本不兼容，请升级 labex-daemon")
	}
	return runErr
}
