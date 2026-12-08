package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/dirlock"
)


// desktopLauncher 是 desktop 命令的启动逻辑。
//
// executable / serviceArgs / env 仅供测试注入；生产路径使用当前进程自身。
type desktopLauncher struct {
	executable  string
	serviceArgs []string
	env         []string

	readyTimeout     time.Duration
	requestTimeout   time.Duration
	exitTimeout      time.Duration
	beforeStart      func()
	onServiceStarted func(*serviceProcess)
}

func newDesktopLauncher() *desktopLauncher {
	return &desktopLauncher{
		executable:     os.Args[0],
		readyTimeout:   launcherReadyTimeout,
		requestTimeout: launcherRequestTimeout,
		exitTimeout:    serviceExitTimeout,
	}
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

	// 探测必须保留错误分类：只有「明确没有 service」才允许启动新的。
	// 端点被拒绝访问、存在但未响应、协议不兼容时端点上已经有东西，
	// 再起一个就会出现两个 service 抢同一把 runtime 锁。
	probeErr := l.probe(client)
	preExisting := probeErr == nil
	var owned *serviceProcess
	if !preExisting {
		if !mayStartService(probeErr) {
			return probeErr
		}
		owned, err = l.startService()
		if err != nil {
			return err
		}
		isOwner, readyErr := l.waitReady(client, owned)
		if readyErr != nil {
			return errors.Join(readyErr, l.discard(owned, stateDir))
		}
		if !isOwner {
			// 另一个 launcher 启动的 service 赢了：它已应答，本次子进程已退出，
			// 不得关闭、也不得再终止任何进程。
			owned = nil
		}
	}

	reqCtx, cancel := context.WithTimeout(context.Background(), l.requestTimeout)
	openErr := client.OpenWindow(reqCtx)
	cancel()
	if openErr == nil {
		// 窗口已交给 service：自建实例继续作为后台服务运行。
		return nil
	}
	if owned == nil {
		return openErr
	}

	// 只有本人启动、且已被 PID 确认是响应者的子进程才允许关闭；
	// 调用前已存在的 service 不得擅自关闭，否则会把用户正在使用的后台服务杀掉。
	if !errors.Is(openErr, desktop.ErrWindowHostUnavailable) {
		return errors.Join(openErr, l.discard(owned, stateDir))
	}
	if stopErr := l.stopOwned(owned, client, stateDir); stopErr != nil {
		return errors.Join(openErr, stopErr)
	}
	return openErr
}

// probe 查询端点上的 service 状态，保留连接阶段的错误分类。
func (l *desktopLauncher) probe(client *desktop.Client) error {
	ctx, cancel := context.WithTimeout(context.Background(), l.requestTimeout)
	defer cancel()
	_, err := client.ServiceStatus(ctx)
	return err
}

// mayStartService 判断探测结果是否允许启动新的 desktop-service。
//
// 只有明确「端点上没有监听者」才成立。版本不兼容、帧格式错误等协议错误
// 同样说明端点上已经有一个不兼容的 service，必须报错退出。
func mayStartService(probeErr error) bool {
	return probeErr != nil && errors.Is(probeErr, desktop.ErrServiceUnavailable)
}

// serviceProcess 是 launcher 启动的 desktop-service 子进程句柄。
//
// 保留 Cmd 与 Wait 结果：判断子进程是否真正退出必须靠 Wait 返回，
// 不能靠 IPC 端点是否可连接来推断。
type serviceProcess struct {
	cmd  *exec.Cmd
	pid  int
	done chan struct{}
	err  error
}

// startService 以脱离 launcher 生命周期的方式启动 desktop-service。
func (l *desktopLauncher) startService() (*serviceProcess, error) {
	if l.beforeStart != nil {
		l.beforeStart()
	}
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
		return nil, fmt.Errorf("%w：启动 desktop-service 失败：%v", desktop.ErrServiceUnavailable, err)
	}

	proc := &serviceProcess{cmd: cmd, pid: cmd.Process.Pid, done: make(chan struct{})}
	go func() {
		defer close(proc.done)
		proc.err = cmd.Wait()
	}()
	if l.onServiceStarted != nil {
		l.onServiceStarted(proc)
	}
	return proc, nil
}

// waitReady 轮询到 service 明确应答，并确认应答者就是本次启动的子进程。
//
// 返回 owned=false 表示端点上是另一个 service（并发 launcher 的胜者）：
// 可以继续使用，但不得关闭它。
func (l *desktopLauncher) waitReady(client *desktop.Client, proc *serviceProcess) (bool, error) {
	deadline := time.Now().Add(l.readyTimeout)
	var lastErr error
	var ownExitedAt time.Time
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), l.requestTimeout)
		status, err := client.ServiceStatus(ctx)
		cancel()
		if err == nil {
			if status.PID == proc.pid {
				return true, nil
			}
			// 应答者不是自己的子进程：说明自己的子进程没抢到 runtime 锁。
			// 等它真正退出后返回，且绝不向这个 service 发 Shutdown。
			if exitErr := l.awaitExit(proc); exitErr != nil {
				return false, exitErr
			}
			return false, nil
		}
		// 权限被拒说明端点上已经有别人的 service：不能再等，也不能覆盖。
		if errors.Is(err, desktop.ErrServiceAccessDenied) {
			return false, fmt.Errorf("本机 IPC 端点拒绝当前用户访问，不启动新的 desktop-service：%w", err)
		}
		lastErr = err

		// 自己的子进程已退出（多半是没抢到 runtime 锁）：端点上的胜出者可能
		// 还在启动，给它一个有界窗口应答，而不是立刻断言启动失败。
		if ownExitedAt.IsZero() {
			select {
			case <-proc.done:
				ownExitedAt = time.Now()
			default:
			}
		} else if time.Since(ownExitedAt) > launcherSupersededGrace {
			return false, fmt.Errorf("desktop-service 启动后立即退出，且端点没有出现其他 service：%w", lastErr)
		}
		time.Sleep(launcherReadyInterval)
	}
	if lastErr == nil {
		lastErr = desktop.ErrServiceUnavailable
	}
	return false, fmt.Errorf("desktop-service 未在 %s 内就绪：%w", l.readyTimeout, lastErr)
}

// stopOwned 关闭本次启动且已确认属于本 launcher 的 service，并等到进程退出、
// runtime 锁释放。
func (l *desktopLauncher) stopOwned(proc *serviceProcess, client *desktop.Client, stateDir string) error {
	// 发 Shutdown 前再确认一次应答者就是自己的子进程：若它已退出、端点被
	// 另一个 service 接管，就只等自己的子进程退出，不关别人的服务。
	if l.servesPID(client, proc.pid) {
		ctx, cancel := context.WithTimeout(context.Background(), l.requestTimeout)
		shutdownErr := client.Shutdown(ctx)
		cancel()
		if shutdownErr != nil {
			// Shutdown 失败时只能终止已确认属于本 launcher 的子进程。
			_ = proc.cmd.Process.Kill()
		}
	}
	if err := l.awaitExit(proc); err != nil {
		return err
	}
	return awaitRuntimeLockReleased(stateDir, l.exitTimeout)
}

// discard 处理启动/打开失败路径上的自建子进程：终止并等待退出与锁释放，
// 不留下空 service 占着 runtime 锁。
func (l *desktopLauncher) discard(proc *serviceProcess, stateDir string) error {
	select {
	case <-proc.done:
	default:
		_ = proc.cmd.Process.Kill()
	}
	if err := l.awaitExit(proc); err != nil {
		return err
	}
	return awaitRuntimeLockReleased(stateDir, l.exitTimeout)
}

// servesPID 报告端点上的 service 是否就是指定 PID 的进程。
func (l *desktopLauncher) servesPID(client *desktop.Client, pid int) bool {
	ctx, cancel := context.WithTimeout(context.Background(), l.requestTimeout)
	defer cancel()
	status, err := client.ServiceStatus(ctx)
	return err == nil && status.PID == pid
}

// awaitExit 等待子进程真正退出（以 Wait 返回为准）。
func (l *desktopLauncher) awaitExit(proc *serviceProcess) error {
	timer := time.NewTimer(l.exitTimeout)
	defer timer.Stop()
	select {
	case <-proc.done:
		return nil
	case <-timer.C:
		return fmt.Errorf("desktop-service（pid %d）未在 %s 内退出", proc.pid, l.exitTimeout)
	}
}

// awaitRuntimeLockReleased 确认 state directory 的 runtime 锁已可重新取得。
func awaitRuntimeLockReleased(stateDir string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for time.Now().Before(deadline) {
		lock, err := dirlock.AcquireRuntime(stateDir)
		if err == nil {
			return lock.Unlock()
		}
		lastErr = err
		time.Sleep(launcherReadyInterval)
	}
	return fmt.Errorf("desktop-service 退出后 runtime 锁仍被占用：%w", lastErr)
}

// kill 供测试收尾使用。
func (p *serviceProcess) kill() {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return
	}
	_ = p.cmd.Process.Kill()
	<-p.done
}