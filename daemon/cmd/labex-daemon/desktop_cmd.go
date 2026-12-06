package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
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
	// serviceShutdownTimeout 是 launcher 关闭自建 stub service 后等待其退出的上限。
	serviceShutdownTimeout = 5 * time.Second
)

// runDesktopService 启动 G1 的最小 desktop-service：runtime 锁 + 本机 IPC。
//
// 它不建立设备通道、不启动 HTTP UI、不创建窗口 host；这些归属 G2/G4/G6/G7。
func runDesktopService(args []string) error {
	return runDesktopServiceWithContext(context.Background(), args)
}

func runDesktopServiceWithContext(parentCtx context.Context, args []string) error {
	flags := flag.NewFlagSet("desktop-service", flag.ContinueOnError)
	if err := flags.Parse(args); err != nil {
		return err
	}

	stateDir, err := daemonStateDir()
	if err != nil {
		return err
	}
	// 先取 runtime 锁再监听 IPC：两个 service 同时可达比直接拒绝更糟。
	runtimeLock, err := acquireDaemonRuntimeLock(stateDir)
	if err != nil {
		return err
	}
	defer func() { _ = runtimeLock.Unlock() }()

	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := signal.NotifyContext(parentCtx, os.Interrupt, syscall.SIGTERM)
	defer cancel()

	shutdown := make(chan struct{})
	server, err := desktop.NewServer(desktop.Endpoint(stateDir), desktop.Handlers{
		// G1 没有窗口 host：OpenWindow 留空，服务端返回 window_host_unavailable。
		Status: func() desktop.ServiceStatus {
			return desktop.ServiceStatus{
				DaemonVersion:       device.EffectiveDaemonVersion(),
				WindowHostAvailable: false,
			}
		},
		Shutdown: func() { close(shutdown) },
	})
	if err != nil {
		return fmt.Errorf("无法启动本机 IPC 服务：%w", err)
	}

	serveErr := make(chan error, 1)
	go func() { serveErr <- server.Serve() }()

	fmt.Printf("desktop-service 已就绪（%s）\n", server.Endpoint())
	select {
	case <-ctx.Done():
	case <-shutdown:
	case err := <-serveErr:
		if err != nil {
			_ = server.Close()
			return err
		}
	}
	_ = server.Close()
	<-server.Done()
	return nil
}

// desktopLauncher 是 desktop 命令的启动逻辑。
//
// executable / serviceArgs / env 仅供测试注入；生产路径使用当前进程自身。
type desktopLauncher struct {
	executable  string
	serviceArgs []string
	env         []string
}

func newDesktopLauncher() *desktopLauncher {
	return &desktopLauncher{executable: os.Args[0]}
}

// runDesktop 连接已有 desktop-service 并请求打开窗口；没有 service 时启动一个
// 最小 service，等待明确 ready 后再发 OpenWindow。
func runDesktop(args []string) error {
	flags := flag.NewFlagSet("desktop", flag.ContinueOnError)
	if err := flags.Parse(args); err != nil {
		return err
	}
	return newDesktopLauncher().run()
}

func (l *desktopLauncher) run() error {
	stateDir, err := daemonStateDir()
	if err != nil {
		return err
	}
	endpoint := desktop.Endpoint(stateDir)
	client := desktop.NewClient(endpoint)

	// 先确认调用前是否已有 service：只有「无 service」才允许启动新的。
	preExisting := l.serviceResponds(client)

	if !preExisting {
		if err := l.startService(); err != nil {
			return err
		}
		if err := l.waitReady(client); err != nil {
			// 本次启动的 service 没就绪：必须关掉它，不留半成品。
			l.stopOwnService(client)
			return err
		}
	}

	reqCtx, cancel := context.WithTimeout(context.Background(), launcherRequestTimeout)
	defer cancel()
	openErr := client.OpenWindow(reqCtx)
	if openErr == nil {
		return nil
	}

	// 只有本次由 launcher 新建的 stub 才允许关闭；调用前已存在的 service
	// 不得擅自关闭，否则会把用户正在使用的后台服务杀掉。
	if !preExisting && errors.Is(openErr, desktop.ErrWindowHostUnavailable) {
		l.stopOwnService(client)
	}
	return openErr
}

func (l *desktopLauncher) serviceResponds(client *desktop.Client) bool {
	ctx, cancel := context.WithTimeout(context.Background(), launcherRequestTimeout)
	defer cancel()
	_, err := client.ServiceStatus(ctx)
	return err == nil
}

// startService 以脱离 launcher 生命周期的方式启动 desktop-service。
func (l *desktopLauncher) startService() error {
	args := l.serviceArgs
	if args == nil {
		args = []string{"desktop-service"}
	}
	cmd := exec.Command(l.executable, args...)
	cmd.Env = l.env
	if l.env == nil {
		cmd.Env = os.Environ()
	}
	detachProcess(cmd)
	// service 的输出丢弃：它有自己的生命周期，不能因 launcher 退出而收到 SIGPIPE。
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("%w：启动 desktop-service 失败：%v", desktop.ErrServiceUnavailable, err)
	}
	// 不 Wait：launcher 退出后 service 继续存活。
	go func() { _ = cmd.Wait() }()
	return nil
}

// waitReady 轮询到 service 明确应答为止。
func (l *desktopLauncher) waitReady(client *desktop.Client) error {
	deadline := time.Now().Add(launcherReadyTimeout)
	var lastErr error
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), launcherRequestTimeout)
		_, err := client.ServiceStatus(ctx)
		cancel()
		if err == nil {
			return nil
		}
		// 端点被拒绝或存在但未响应说明已有别的 service：不能再等，也不能覆盖。
		if errors.Is(err, desktop.ErrServiceAccessDenied) {
			return fmt.Errorf("本机 IPC 端点拒绝当前用户访问，不启动新的 desktop-service：%w", err)
		}
		lastErr = err
		time.Sleep(launcherReadyInterval)
	}
	if lastErr == nil {
		lastErr = desktop.ErrServiceUnavailable
	}
	return fmt.Errorf("%w：desktop-service 未在 %s 内就绪：%v", desktop.ErrServiceUnavailable, launcherReadyTimeout, lastErr)
}

// stopOwnService 向本次新建的 service 发送 Shutdown 并等待其退出、锁释放。
func (l *desktopLauncher) stopOwnService(client *desktop.Client) {
	ctx, cancel := context.WithTimeout(context.Background(), launcherRequestTimeout)
	defer cancel()
	if err := client.Shutdown(ctx); err != nil {
		return
	}
	deadline := time.Now().Add(serviceShutdownTimeout)
	for time.Now().Before(deadline) {
		if !l.serviceResponds(client) {
			return
		}
		time.Sleep(launcherReadyInterval)
	}
}
