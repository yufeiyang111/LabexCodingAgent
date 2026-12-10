package desktop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/dirlock"
)

const (
	// DefaultReadyTimeout 是 launcher 等待自建 service 就绪的上限。
	DefaultReadyTimeout = 10 * time.Second
	// DefaultReadyInterval 是等待 service 就绪时的轮询间隔。
	DefaultReadyInterval = 50 * time.Millisecond
	// DefaultRequestTimeout 是单次短控制面 IPC 请求超时。
	DefaultRequestTimeout = 5 * time.Second
	// DefaultOpenWindowTimeout 覆盖 service 启动或激活 UI host 的完整窗口期。
	DefaultOpenWindowTimeout = 20 * time.Second
	// DefaultExitTimeout 是等待自建子进程退出、runtime 锁释放的上限。
	DefaultExitTimeout = 10 * time.Second
	// DefaultSupersededGrace 是自身子进程退出后等待并发胜出者应答的有界窗口。
	DefaultSupersededGrace = 3 * time.Second
)

// Launcher 连接或按需启动单实例 desktop-service 并发送 OpenWindow 请求。
type Launcher struct {
	Executable        string
	ServiceArgs       []string
	Env               []string
	StateDir          string
	ReadyTimeout      time.Duration
	RequestTimeout    time.Duration
	OpenWindowTimeout time.Duration
	ExitTimeout       time.Duration
	BeforeStart       func()
	OnServiceStarted  func(*ServiceProcess)
}

// ServiceProcess 表示本次 launcher 启动的 desktop-service 子进程句柄。
type ServiceProcess struct {
	Cmd  *exec.Cmd
	PID  int
	Done chan struct{}
	Err  error
}

// Kill 强制终止并等待本 launcher 创建的子进程句柄退出。
func (p *ServiceProcess) Kill() {
	if p == nil || p.Cmd == nil || p.Cmd.Process == nil {
		return
	}
	_ = p.Cmd.Process.Kill()
	<-p.Done
}

// MayStartService 仅在端点明确无监听者（service_unavailable）时允许启动新 service。
func MayStartService(probeErr error) bool {
	return probeErr != nil && errors.Is(probeErr, ErrServiceUnavailable)
}

func (l *Launcher) Run() error {
	if l.StateDir == "" {
		return errors.New("desktop launcher stateDir is required")
	}
	endpoint := Endpoint(l.StateDir)
	client := NewClient(endpoint)

	probeErr := l.Probe(client)
	var owned *ServiceProcess
	if probeErr != nil {
		if !MayStartService(probeErr) {
			return probeErr
		}
		var err error
		owned, err = l.StartService()
		if err != nil {
			return err
		}
		isOwner, readyErr := l.WaitReady(client, owned)
		if readyErr != nil {
			return errors.Join(readyErr, l.Discard(owned))
		}
		if !isOwner {
			owned = nil
		}
	}

	reqCtx, cancel := context.WithTimeout(context.Background(), l.openWindowTimeout())
	openErr := client.OpenWindow(reqCtx)
	cancel()
	if openErr == nil {
		return nil
	}
	if owned == nil {
		return openErr
	}
	if !errors.Is(openErr, ErrWindowHostUnavailable) {
		return errors.Join(openErr, l.Discard(owned))
	}
	if stopErr := l.StopOwned(owned, client); stopErr != nil {
		return errors.Join(openErr, stopErr)
	}
	return openErr
}

func (l *Launcher) Probe(client *Client) error {
	ctx, cancel := context.WithTimeout(context.Background(), l.requestTimeout())
	defer cancel()
	_, err := client.ServiceStatus(ctx)
	return err
}

func (l *Launcher) StartService() (*ServiceProcess, error) {
	if l.BeforeStart != nil {
		l.BeforeStart()
	}
	if l.Executable == "" {
		return nil, fmt.Errorf("%w：desktop-service 可执行文件路径为空", ErrServiceUnavailable)
	}
	args := l.ServiceArgs
	if args == nil {
		args = []string{"desktop-service"}
	}
	cmd := exec.Command(l.Executable, args...)
	cmd.Env = l.Env
	if l.Env == nil {
		cmd.Env = os.Environ()
	}
	DetachProcess(cmd)
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("%w：启动 desktop-service 失败：%v", ErrServiceUnavailable, err)
	}

	proc := &ServiceProcess{Cmd: cmd, PID: cmd.Process.Pid, Done: make(chan struct{})}
	go func() {
		defer close(proc.Done)
		proc.Err = cmd.Wait()
	}()
	if l.OnServiceStarted != nil {
		l.OnServiceStarted(proc)
	}
	return proc, nil
}

func (l *Launcher) WaitReady(client *Client, proc *ServiceProcess) (bool, error) {
	readyTimeout := l.readyTimeout()
	deadline := time.Now().Add(readyTimeout)
	var lastErr error
	var ownExitedAt time.Time
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), l.requestTimeout())
		status, err := client.ServiceStatus(ctx)
		cancel()
		if err == nil {
			if status.PID == proc.PID {
				return true, nil
			}
			if exitErr := l.awaitExit(proc); exitErr != nil {
				return false, exitErr
			}
			return false, nil
		}
		if errors.Is(err, ErrServiceAccessDenied) {
			return false, fmt.Errorf("本机 IPC 端点拒绝当前用户访问，不启动新的 desktop-service：%w", err)
		}
		lastErr = err

		if ownExitedAt.IsZero() {
			select {
			case <-proc.Done:
				ownExitedAt = time.Now()
			default:
			}
		} else if time.Since(ownExitedAt) > DefaultSupersededGrace {
			return false, fmt.Errorf("desktop-service 启动后立即退出，且端点没有出现其他 service：%w", lastErr)
		}
		time.Sleep(DefaultReadyInterval)
	}
	if lastErr == nil {
		lastErr = ErrServiceUnavailable
	}
	return false, fmt.Errorf("desktop-service 未在 %s 内就绪：%w", readyTimeout, lastErr)
}

func (l *Launcher) StopOwned(proc *ServiceProcess, client *Client) error {
	if l.servesPID(client, proc.PID) {
		ctx, cancel := context.WithTimeout(context.Background(), l.requestTimeout())
		shutdownErr := client.Shutdown(ctx)
		cancel()
		if shutdownErr != nil {
			_ = proc.Cmd.Process.Kill()
		}
	}
	if err := l.awaitExit(proc); err != nil {
		return err
	}
	return AwaitRuntimeLockReleased(l.StateDir, l.exitTimeout())
}

func (l *Launcher) Discard(proc *ServiceProcess) error {
	select {
	case <-proc.Done:
	default:
		_ = proc.Cmd.Process.Kill()
	}
	if err := l.awaitExit(proc); err != nil {
		return err
	}
	return AwaitRuntimeLockReleased(l.StateDir, l.exitTimeout())
}

func (l *Launcher) servesPID(client *Client, pid int) bool {
	ctx, cancel := context.WithTimeout(context.Background(), l.requestTimeout())
	defer cancel()
	status, err := client.ServiceStatus(ctx)
	return err == nil && status.PID == pid
}

func (l *Launcher) awaitExit(proc *ServiceProcess) error {
	timeout := l.exitTimeout()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-proc.Done:
		return nil
	case <-timer.C:
		return fmt.Errorf("desktop-service（pid %d）未在 %s 内退出", proc.PID, timeout)
	}
}

// AwaitRuntimeLockReleased 确认 state directory 的 runtime 锁已可重新取得。
func AwaitRuntimeLockReleased(stateDir string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for time.Now().Before(deadline) {
		lock, err := dirlock.AcquireRuntime(stateDir)
		if err == nil {
			return lock.Unlock()
		}
		lastErr = err
		time.Sleep(DefaultReadyInterval)
	}
	return fmt.Errorf("desktop-service 退出后 runtime 锁仍被占用：%w", lastErr)
}

func (l *Launcher) readyTimeout() time.Duration {
	if l.ReadyTimeout > 0 {
		return l.ReadyTimeout
	}
	return DefaultReadyTimeout
}

func (l *Launcher) requestTimeout() time.Duration {
	if l.RequestTimeout > 0 {
		return l.RequestTimeout
	}
	return DefaultRequestTimeout
}

func (l *Launcher) openWindowTimeout() time.Duration {
	if l.OpenWindowTimeout > 0 {
		return l.OpenWindowTimeout
	}
	if l.RequestTimeout > 0 {
		return l.RequestTimeout
	}
	return DefaultOpenWindowTimeout
}

func (l *Launcher) exitTimeout() time.Duration {
	if l.ExitTimeout > 0 {
		return l.ExitTimeout
	}
	return DefaultExitTimeout
}
