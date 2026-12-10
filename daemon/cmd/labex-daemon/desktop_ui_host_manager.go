package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sync"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

const (
	uiHostStartupTimeout = 15 * time.Second
	uiHostCommandTimeout = 5 * time.Second
)

type uiHostCommandType = desktop.HostMessageType

const (
	uiHostCommandBootstrap = desktop.HostCommandBootstrap
	uiHostCommandActivate  = desktop.HostCommandActivate
	uiHostCommandShutdown  = desktop.HostCommandShutdown
)

type uiHostCommand = desktop.HostMessage

type uiHostProcess interface {
	Ready(context.Context) error
	Send(context.Context, uiHostCommand) error
	Wait() error
	Stop(context.Context) error
}

type uiHostProcessFactory interface {
	Start(context.Context) (uiHostProcess, error)
}

type uiHostManager struct {
	mu           sync.Mutex
	sessions     *tray.UISessionManager
	origin       string
	uiURL        string
	factory      uiHostProcessFactory
	capabilities []tray.SessionCapability
	lifeCtx      context.Context
	lifeCancel   context.CancelFunc
	// issueBootstrap is an injectable seam used to verify revocation on startup failures.
	issueBootstrap func() (tray.HostSessionGrant, error)
	process        uiHostProcess
	grant          tray.HostSessionGrant
	monitorDone    chan struct{}
	startDone      chan struct{}
	closed         bool
	starting       bool
	changed        chan struct{}
}

func newUIHostManager(sessions *tray.UISessionManager, uiURL string, factory uiHostProcessFactory, caps ...tray.SessionCapability) *uiHostManager {
	if len(caps) == 0 {
		caps = []tray.SessionCapability{tray.CapabilitySync, tray.CapabilityShutdown}
	}
	lifeCtx, lifeCancel := context.WithCancel(context.Background())
	manager := &uiHostManager{
		sessions:     sessions,
		origin:       uiOrigin(uiURL),
		uiURL:        uiURL,
		factory:      factory,
		capabilities: append([]tray.SessionCapability(nil), caps...),
		lifeCtx:      lifeCtx,
		lifeCancel:   lifeCancel,
		changed:      make(chan struct{}),
	}
	if sessions != nil {
		manager.issueBootstrap = func() (tray.HostSessionGrant, error) {
			return sessions.IssueBootstrap("", manager.capabilities...)
		}
	}
	return manager
}

func uiOrigin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Opaque != "" || u.Hostname() != "127.0.0.1" || u.Port() == "" {
		return ""
	}
	if u.Path != "" && u.Path != "/" || u.RawQuery != "" || u.Fragment != "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func (m *uiHostManager) Open(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	retriedDeadHost := false
	for {
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return errors.New("UI host manager is closed")
		}
		if m.origin == "" || m.factory == nil || m.sessions == nil {
			m.mu.Unlock()
			return errors.New("UI host is not configured")
		}
		if m.process != nil {
			process := m.process
			grant := m.grant
			m.mu.Unlock()
			commandCtx, cancel := mergeManagerContext(ctx, m.lifeCtx, uiHostCommandTimeout)
			err := process.Send(commandCtx, uiHostCommand{Type: uiHostCommandActivate})
			cancel()
			if err == nil || retriedDeadHost || ctx.Err() != nil || m.lifeCtx.Err() != nil {
				return err
			}
			retriedDeadHost = true
			m.retireDeadProcess(process, grant)
			continue
		}
		if m.starting {
			changed := m.changed
			m.mu.Unlock()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-m.lifeCtx.Done():
				return errors.New("UI host manager is closed")
			case <-changed:
				continue
			}
		}
		m.starting = true
		startDone := make(chan struct{})
		m.startDone = startDone
		m.notifyLocked()
		m.mu.Unlock()
		return m.start(ctx, startDone)
	}
}

func (m *uiHostManager) retireDeadProcess(process uiHostProcess, grant tray.HostSessionGrant) {
	if grant.HostID != "" {
		grant.Revoke()
	}
	stopCtx, cancel := context.WithTimeout(context.Background(), uiHostCommandTimeout)
	_ = process.Stop(stopCtx)
	cancel()
	m.mu.Lock()
	if m.process == process {
		m.process = nil
		m.grant = tray.HostSessionGrant{}
		m.monitorDone = nil
		m.notifyLocked()
	}
	m.mu.Unlock()
}

func (m *uiHostManager) start(ctx context.Context, startDone chan struct{}) error {
	if m.issueBootstrap == nil {
		m.finishStarting(startDone)
		return errors.New("UI bootstrap issuer is not configured")
	}
	grant, err := m.issueBootstrap()
	if err != nil {
		m.finishStarting(startDone)
		return fmt.Errorf("issue UI bootstrap: %w", err)
	}

	opCtx, opCancel := mergeManagerContext(ctx, m.lifeCtx, 0)
	defer opCancel()

	process, err := m.factory.Start(opCtx)
	if err != nil {
		grant.Revoke()
		m.finishStarting(startDone)
		return fmt.Errorf("start UI host: %w", err)
	}
	readyCtx, cancel := context.WithTimeout(opCtx, uiHostStartupTimeout)
	err = process.Ready(readyCtx)
	cancel()
	if err != nil {
		grant.Revoke()
		stopProcessBestEffort(process)
		m.finishStarting(startDone)
		return fmt.Errorf("UI host failed to become ready: %w", err)
	}
	commandCtx, commandCancel := context.WithTimeout(opCtx, uiHostCommandTimeout)
	err = process.Send(commandCtx, uiHostCommand{
		Type:   uiHostCommandBootstrap,
		Origin: m.origin,
		URL:    m.uiURL,
		Token:  grant.BootstrapToken,
	})
	commandCancel()
	grant.BootstrapToken = ""
	if err != nil {
		grant.Revoke()
		stopProcessBestEffort(process)
		m.finishStarting(startDone)
		return fmt.Errorf("send bootstrap to UI host: %w", err)
	}

	m.mu.Lock()
	if m.closed {
		m.starting = false
		if m.startDone == startDone {
			m.startDone = nil
		}
		m.notifyLocked()
		m.mu.Unlock()
		close(startDone)
		grant.Revoke()
		stopProcessBestEffort(process)
		return errors.New("UI host manager closed while host was starting")
	}
	monitorDone := make(chan struct{})
	m.process = process
	m.grant = grant
	m.monitorDone = monitorDone
	m.starting = false
	if m.startDone == startDone {
		m.startDone = nil
	}
	m.notifyLocked()
	m.mu.Unlock()
	close(startDone)
	go m.monitor(process, grant, monitorDone)
	return nil
}

func (m *uiHostManager) monitor(process uiHostProcess, grant tray.HostSessionGrant, monitorDone chan struct{}) {
	defer close(monitorDone)
	_ = process.Wait()
	grant.Revoke()
	m.mu.Lock()
	if m.process == process {
		m.process = nil
		m.grant = tray.HostSessionGrant{}
		m.monitorDone = nil
		m.notifyLocked()
	}
	m.mu.Unlock()
}

func (m *uiHostManager) Close() error {
	m.mu.Lock()
	if m.closed {
		startDone, monitorDone := m.startDone, m.monitorDone
		m.mu.Unlock()
		waitSignal(startDone)
		waitSignal(monitorDone)
		return nil
	}
	m.closed = true
	m.lifeCancel()
	process, grant := m.process, m.grant
	startDone, monitorDone := m.startDone, m.monitorDone
	m.process, m.grant = nil, tray.HostSessionGrant{}
	m.notifyLocked()
	m.mu.Unlock()

	if grant.HostID != "" {
		grant.Revoke()
	}
	var stopErr error
	if process != nil {
		ctx, cancel := context.WithTimeout(context.Background(), uiHostCommandTimeout)
		stopErr = process.Stop(ctx)
		cancel()
	}
	waitSignal(startDone)
	waitSignal(monitorDone)
	return stopErr
}

func (m *uiHostManager) finishStarting(startDone chan struct{}) {
	m.mu.Lock()
	m.starting = false
	if m.startDone == startDone {
		m.startDone = nil
	}
	m.notifyLocked()
	m.mu.Unlock()
	close(startDone)
}

func (m *uiHostManager) notifyLocked() {
	close(m.changed)
	m.changed = make(chan struct{})
}

func stopProcessBestEffort(process uiHostProcess) {
	ctx, cancel := context.WithTimeout(context.Background(), uiHostCommandTimeout)
	_ = process.Stop(ctx)
	cancel()
}

func mergeManagerContext(parent, lifeCtx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	var ctx context.Context
	var cancel context.CancelFunc
	if timeout > 0 {
		ctx, cancel = context.WithTimeout(parent, timeout)
	} else {
		ctx, cancel = context.WithCancel(parent)
	}
	stopAfter := context.AfterFunc(lifeCtx, cancel)
	return ctx, func() {
		stopAfter()
		cancel()
	}
}

func waitSignal(ch <-chan struct{}) {
	if ch != nil {
		<-ch
	}
}
