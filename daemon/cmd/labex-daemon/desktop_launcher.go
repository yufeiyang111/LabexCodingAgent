package main

import (
	"flag"
	"os"
	"os/exec"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
)

// desktopLauncher 是 desktop 命令的启动逻辑包装，复用了 desktop.Launcher。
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

// runDesktop 连接已有 desktop-service 并请求打开窗口；没有 service 时按需启动后再发 OpenWindow。
func runDesktop(args []string) error {
	flags := flag.NewFlagSet("desktop", flag.ContinueOnError)
	if err := flags.Parse(args); err != nil {
		return err
	}
	return newDesktopLauncher().run()
}

func (l *desktopLauncher) toShared(stateDir string) *desktop.Launcher {
	shared := &desktop.Launcher{
		Executable:     l.executable,
		ServiceArgs:    l.serviceArgs,
		Env:            l.env,
		StateDir:       stateDir,
		ReadyTimeout:   l.readyTimeout,
		RequestTimeout: l.requestTimeout,
		ExitTimeout:    l.exitTimeout,
		BeforeStart:    l.beforeStart,
	}
	if l.onServiceStarted != nil {
		shared.OnServiceStarted = func(proc *desktop.ServiceProcess) {
			l.onServiceStarted(wrapServiceProcess(proc))
		}
	}
	return shared
}

func (l *desktopLauncher) run() error {
	stateDir, err := daemonStateDir("")
	if err != nil {
		return err
	}
	return l.toShared(stateDir).Run()
}

func mayStartService(probeErr error) bool {
	return desktop.MayStartService(probeErr)
}

type serviceProcess struct {
	cmd  *exec.Cmd
	pid  int
	done chan struct{}
	err  error
}

func wrapServiceProcess(proc *desktop.ServiceProcess) *serviceProcess {
	if proc == nil {
		return nil
	}
	wrapped := &serviceProcess{cmd: proc.Cmd, pid: proc.PID, done: make(chan struct{})}
	go func() {
		<-proc.Done
		wrapped.err = proc.Err
		close(wrapped.done)
	}()
	return wrapped
}

func (p *serviceProcess) toShared() *desktop.ServiceProcess {
	if p == nil {
		return nil
	}
	return &desktop.ServiceProcess{Cmd: p.cmd, PID: p.pid, Done: p.done, Err: p.err}
}

func (p *serviceProcess) kill() {
	p.toShared().Kill()
}

func (l *desktopLauncher) startService() (*serviceProcess, error) {
	proc, err := l.toShared("").StartService()
	if err != nil {
		return nil, err
	}
	return wrapServiceProcess(proc), nil
}

func (l *desktopLauncher) waitReady(client *desktop.Client, proc *serviceProcess) (bool, error) {
	return l.toShared("").WaitReady(client, proc.toShared())
}

func (l *desktopLauncher) stopOwned(proc *serviceProcess, client *desktop.Client, stateDir string) error {
	return l.toShared(stateDir).StopOwned(proc.toShared(), client)
}
