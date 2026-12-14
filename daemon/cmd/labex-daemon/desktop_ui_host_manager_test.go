package main

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

type fakeUIHostProcess struct {
	commands chan uiHostCommand
	done     chan error
	once     sync.Once
	readyFn  func(context.Context) error
	sendErr  atomic.Value
	stopped  atomic.Bool
}

func newFakeUIHostProcess() *fakeUIHostProcess {
	return &fakeUIHostProcess{commands: make(chan uiHostCommand, 16), done: make(chan error, 1)}
}
func (p *fakeUIHostProcess) Send(ctx context.Context, cmd uiHostCommand) error {
	if stored := p.sendErr.Load(); stored != nil {
		if err, ok := stored.(error); ok && err != nil {
			return err
		}
	}
	select {
	case p.commands <- cmd:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (p *fakeUIHostProcess) Ready(ctx context.Context) error {
	if p.readyFn != nil {
		return p.readyFn(ctx)
	}
	return nil
}
func (p *fakeUIHostProcess) Bootstrap(_ context.Context, origin, targetURL, token string) error {
	return p.Send(context.Background(), uiHostCommand{Type: uiHostCommandBootstrap, Origin: origin, URL: targetURL, Token: token})
}
func (p *fakeUIHostProcess) Wait() error {
	err, ok := <-p.done
	if !ok {
		return nil
	}
	return err
}
func (p *fakeUIHostProcess) Stop(context.Context) error {
	p.stopped.Store(true)
	p.exit(nil)
	return nil
}
func (p *fakeUIHostProcess) exit(err error) { p.once.Do(func() { p.done <- err; close(p.done) }) }

type fakeUIHostProcessFactory struct {
	mu        sync.Mutex
	processes []*fakeUIHostProcess
	startErr  error
	startHook func(*fakeUIHostProcess)
}

func (f *fakeUIHostProcessFactory) Start(_ context.Context) (uiHostProcess, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.startErr != nil {
		return nil, f.startErr
	}
	p := newFakeUIHostProcess()
	if f.startHook != nil {
		f.startHook(p)
	}
	f.processes = append(f.processes, p)
	return p, nil
}
func (f *fakeUIHostProcessFactory) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.processes)
}
func (f *fakeUIHostProcessFactory) process(i int) *fakeUIHostProcess {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.processes[i]
}

func TestUIHostManagerReusesWindowAndRevokesWhenHostExits(t *testing.T) {
	sessions := tray.NewUISessionManager(tray.UISessionConfig{})
	factory := &fakeUIHostProcessFactory{}
	manager := newUIHostManager(sessions, "http://127.0.0.1:43127/", factory)
	defer manager.Close()

	if err := manager.Open(context.Background()); err != nil {
		t.Fatal(err)
	}
	if factory.count() != 1 {
		t.Fatalf("initial Open started %d hosts, want 1", factory.count())
	}
	first := factory.process(0)
	bootstrap := <-first.commands
	if bootstrap.Type != uiHostCommandBootstrap || bootstrap.Origin != "http://127.0.0.1:43127" || bootstrap.Token == "" {
		t.Fatalf("unexpected bootstrap command: %#v", bootstrap)
	}
	if err := manager.Open(context.Background()); err != nil {
		t.Fatal(err)
	}
	if factory.count() != 1 {
		t.Fatalf("second Open started another host: %d", factory.count())
	}
	activate := <-first.commands
	if activate.Type != uiHostCommandActivate {
		t.Fatalf("second Open command = %q, want activate", activate.Type)
	}

	sessionSecret, _, err := sessions.ExchangeBootstrap(bootstrap.Token)
	if err != nil {
		t.Fatalf("exchange host bootstrap: %v", err)
	}
	first.exit(nil)
	awaitUIHostManagerIdle(t, manager)
	if _, _, err := sessions.ExchangeBootstrap(bootstrap.Token); !errors.Is(err, tray.ErrInvalidBootstrap) {
		t.Fatalf("bootstrap after host exit remains valid: %v", err)
	}
	if _, err := sessions.Authorize(sessionSecret, tray.CapabilitySync); !errors.Is(err, tray.ErrSessionUnauthorized) {
		t.Fatalf("session after host exit remains valid: %v", err)
	}
	if err := manager.Open(context.Background()); err != nil {
		t.Fatal(err)
	}
	if factory.count() != 2 {
		t.Fatalf("Open after exit started %d hosts, want 2", factory.count())
	}
}

func TestUIHostManagerFailedStartRevokesBootstrap(t *testing.T) {
	sessions := tray.NewUISessionManager(tray.UISessionConfig{})
	factory := &fakeUIHostProcessFactory{startErr: errors.New("launch failed")}
	manager := newUIHostManager(sessions, "http://127.0.0.1:43127/", factory)
	var grant tray.HostSessionGrant
	manager.issueBootstrap = func() (tray.HostSessionGrant, error) {
		var err error
		grant, err = sessions.IssueBootstrap("", tray.CapabilitySync, tray.CapabilityShutdown)
		return grant, err
	}
	defer manager.Close()
	if err := manager.Open(context.Background()); err == nil {
		t.Fatal("expected host start failure")
	}
	if _, _, err := sessions.ExchangeBootstrap(grant.BootstrapToken); !errors.Is(err, tray.ErrInvalidBootstrap) {
		t.Fatalf("failed startup left bootstrap usable: %v", err)
	}
}

func TestUIHostManagerCloseStopsHostAndRevokesSession(t *testing.T) {
	sessions := tray.NewUISessionManager(tray.UISessionConfig{})
	factory := &fakeUIHostProcessFactory{}
	manager := newUIHostManager(sessions, "http://127.0.0.1:43127/", factory)
	if err := manager.Open(context.Background()); err != nil {
		t.Fatal(err)
	}
	p := factory.process(0)
	bootstrap := <-p.commands
	if err := manager.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := sessions.ExchangeBootstrap(bootstrap.Token); !errors.Is(err, tray.ErrInvalidBootstrap) {
		t.Fatalf("bootstrap after manager close remains valid: %v", err)
	}
	if err := manager.Open(context.Background()); err == nil {
		t.Fatal("Open succeeded after Close")
	}
}

func awaitUIHostManagerIdle(t *testing.T, manager *uiHostManager) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		manager.mu.Lock()
		idle := manager.process == nil
		manager.mu.Unlock()
		if idle {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("UI host manager did not return to idle after host exit")
}

func TestUIHostManagerConcurrentOpensStartSingleHostAndActivate(t *testing.T) {
	sessions := tray.NewUISessionManager(tray.UISessionConfig{})
	readyEntered := make(chan struct{}, 1)
	readyRelease := make(chan struct{})
	factory := &fakeUIHostProcessFactory{
		startHook: func(p *fakeUIHostProcess) {
			p.readyFn = func(ctx context.Context) error {
				select {
				case readyEntered <- struct{}{}:
				default:
				}
				select {
				case <-readyRelease:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}
		},
	}
	manager := newUIHostManager(sessions, "http://127.0.0.1:43127/", factory)
	defer manager.Close()

	const callers = 6
	errs := make(chan error, callers)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		errs <- manager.Open(context.Background())
	}()
	<-readyEntered

	for i := 1; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- manager.Open(context.Background())
		}()
	}
	time.Sleep(15 * time.Millisecond)
	close(readyRelease)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent Open returned error: %v", err)
		}
	}
	if factory.count() != 1 {
		t.Fatalf("concurrent Open started %d hosts, want 1", factory.count())
	}
	p := factory.process(0)
	firstCmd := <-p.commands
	if firstCmd.Type != uiHostCommandBootstrap {
		t.Fatalf("first command = %q, want bootstrap", firstCmd.Type)
	}
}

func TestUIHostManagerCloseWhileStartingCancelsReadyStopsHostAndRevokesGrant(t *testing.T) {
	sessions := tray.NewUISessionManager(tray.UISessionConfig{})
	readyEntered := make(chan struct{}, 1)
	readyExited := make(chan struct{}, 1)
	factory := &fakeUIHostProcessFactory{
		startHook: func(p *fakeUIHostProcess) {
			p.readyFn = func(ctx context.Context) error {
				select {
				case readyEntered <- struct{}{}:
				default:
				}
				<-ctx.Done()
				close(readyExited)
				return ctx.Err()
			}
		},
	}
	manager := newUIHostManager(sessions, "http://127.0.0.1:43127/", factory)
	var grant tray.HostSessionGrant
	manager.issueBootstrap = func() (tray.HostSessionGrant, error) {
		var err error
		grant, err = sessions.IssueBootstrap("", tray.CapabilitySync, tray.CapabilityShutdown)
		return grant, err
	}

	openDone := make(chan error, 1)
	go func() { openDone <- manager.Open(context.Background()) }()
	<-readyEntered

	closeDone := make(chan error, 1)
	go func() { closeDone <- manager.Close() }()

	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("Close returned error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close deadlocked or waited for startup timeout while Ready blocked")
	}
	select {
	case <-readyExited:
	default:
		t.Fatal("Close must wait for in-flight start/Ready stop before returning")
	}
	if !factory.process(0).stopped.Load() {
		t.Fatal("half-started UI host process must be stopped before Close returns")
	}
	if err := <-openDone; err == nil {
		t.Fatal("Open interrupted by Close must fail")
	}
	if _, _, err := sessions.ExchangeBootstrap(grant.BootstrapToken); !errors.Is(err, tray.ErrInvalidBootstrap) {
		t.Fatalf("bootstrap after Close during startup remains valid: %v", err)
	}
}

func TestUIHostManagerActivateFailsAfterDeadProcessRestartsFreshHost(t *testing.T) {
	sessions := tray.NewUISessionManager(tray.UISessionConfig{})
	factory := &fakeUIHostProcessFactory{}
	manager := newUIHostManager(sessions, "http://127.0.0.1:43127/", factory)
	defer manager.Close()

	if err := manager.Open(context.Background()); err != nil {
		t.Fatal(err)
	}
	first := factory.process(0)
	firstBoot := <-first.commands
	// 模拟进程管道先失败，随后才退出：第二次 Open 应识别死进程并重启新宿主。
	first.sendErr.Store(errors.New("broken pipe"))
	first.exit(errors.New("crashed"))

	if err := manager.Open(context.Background()); err != nil {
		t.Fatalf("Open after crashed host send failure: %v", err)
	}
	if factory.count() != 2 {
		t.Fatalf("expected restart to launch host #2, got %d", factory.count())
	}
	if _, _, err := sessions.ExchangeBootstrap(firstBoot.Token); !errors.Is(err, tray.ErrInvalidBootstrap) {
		t.Fatalf("old host bootstrap must be revoked after crash restart: %v", err)
	}
}
