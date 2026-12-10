package linuxui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"sync"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

const (
	defaultStartupTimeout = 10 * time.Second
	defaultCallTimeout    = 5 * time.Second
	defaultKillGrace      = 2 * time.Second
)

// BrowserSession 表示单个已连接 CDP 通道的独立进程组系统浏览器会话及临时 profile。
type BrowserSession interface {
	CDP() CDPConn
	KillAndWait(grace time.Duration) error
	Wait() error
	Done() <-chan struct{}
	Stderr() string
	CleanupProfile() error
}

// RunOptions 配置 Linux UI 宿主的管道、外部链接打开器、通知与浏览器启动实现。
type RunOptions struct {
	CtrlIn         io.Reader
	CtrlOut        io.Writer
	StartBrowser   func(context.Context) (BrowserSession, error)
	OpenExternal   func(string) error
	NotifyError    func(context.Context, string, string)
	StartupTimeout time.Duration
}

type hostRuntime struct {
	opts          RunOptions
	sess          BrowserSession
	cdp           CDPConn
	mainTargetID  string
	mainSessionID string

	outMu sync.Mutex

	navMu        sync.RWMutex
	uiOrigin     string
	allowBlank   bool
	bootstrapped bool

	mainClosed chan struct{}
	closeOnce  sync.Once
}

// RunHost 运行遵循 service 控制管道协议的 Linux Chrome/Chromium app-mode UI 宿主。
func RunHost(ctx context.Context, opts RunOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.CtrlIn == nil {
		opts.CtrlIn = os.Stdin
	}
	if opts.CtrlOut == nil {
		opts.CtrlOut = os.Stdout
	}
	if opts.OpenExternal == nil {
		opts.OpenExternal = tray.OSLauncher{}.OpenURL
	}
	if opts.NotifyError == nil {
		opts.NotifyError = NotifyDesktopError
	}
	if opts.StartBrowser == nil {
		opts.StartBrowser = startPlatformBrowser
	}
	timeout := opts.StartupTimeout
	if timeout <= 0 {
		timeout = defaultStartupTimeout
	}

	r := &hostRuntime{
		opts:       opts,
		allowBlank: true,
		mainClosed: make(chan struct{}),
	}

	startCtx, cancelStart := context.WithTimeout(ctx, timeout)
	sess, err := opts.StartBrowser(startCtx)
	cancelStart()
	if err != nil {
		r.reportFatal(err)
		return err
	}
	r.sess = sess
	r.cdp = sess.CDP()

	var cleanupOnce sync.Once
	cleanup := func() error {
		var cleanErr error
		cleanupOnce.Do(func() {
			_ = r.cdp.Close()
			if err := r.sess.KillAndWait(defaultKillGrace); err != nil {
				cleanErr = err
			}
			<-r.sess.Done()
			if err := r.sess.CleanupProfile(); err != nil && cleanErr == nil {
				cleanErr = err
			}
		})
		return cleanErr
	}
	defer func() { _ = cleanup() }()

	if err := r.initializeMainPage(ctx); err != nil {
		r.reportFatal(err)
		return err
	}

	eventDone := make(chan struct{})
	go func() {
		defer close(eventDone)
		r.handleCDPEvents(ctx)
	}()

	if err := r.sendEvent(desktop.HostMessage{Type: desktop.HostEventReady}); err != nil {
		return err
	}

	cmdCh := make(chan desktop.HostMessage, 8)
	cmdErrCh := make(chan error, 1)
	go func() {
		for {
			msg, err := desktop.ReadHostFrame(opts.CtrlIn)
			if err != nil {
				cmdErrCh <- err
				return
			}
			select {
			case cmdCh <- msg:
			case <-r.mainClosed:
				return
			case <-ctx.Done():
				return
			}
		}
	}()

	var runErr error
loop:
	for {
		select {
		case msg := <-cmdCh:
			done, err := r.handleHostCommand(ctx, msg)
			if err != nil {
				runErr = err
				break loop
			}
			if done {
				break loop
			}
		case err := <-cmdErrCh:
			if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
				log.Printf("[linuxui] control pipe closed: %v", err)
			}
			break loop
		case <-r.mainClosed:
			break loop
		case <-r.cdp.Closed():
			break loop
		case <-r.sess.Done():
			break loop
		case <-ctx.Done():
			break loop
		}
	}

	if err := cleanup(); err != nil && runErr == nil {
		runErr = err
	}
	<-eventDone
	return runErr
}

func (r *hostRuntime) handleHostCommand(ctx context.Context, msg desktop.HostMessage) (bool, error) {
	switch msg.Type {
	case desktop.HostCommandBootstrap:
		origin := msg.Origin
		targetURL := msg.URL
		token := msg.Token
		msg.Token = ""
		err := r.handleBootstrap(ctx, origin, targetURL, token)
		token = ""
		if err != nil {
			_ = r.sendEvent(desktop.HostMessage{
				Type:    desktop.HostEventError,
				Code:    "invalid_bootstrap",
				Message: err.Error(),
			})
			return true, err
		}
		return false, nil
	case desktop.HostCommandActivate:
		r.activateWindow(ctx)
		return false, nil
	case desktop.HostCommandShutdown:
		return true, nil
	default:
		return false, nil
	}
}

func (r *hostRuntime) handleBootstrap(ctx context.Context, origin, targetURL, token string) error {
	if err := desktop.ValidateBootstrapTarget(targetURL, origin); err != nil {
		token = ""
		return err
	}
	cleanOrigin, err := desktop.ParseLoopbackUIOrigin(origin)
	if err != nil {
		token = ""
		return err
	}
	script, err := desktop.BuildBootstrapScript(cleanOrigin, token)
	token = ""
	if err != nil {
		return err
	}

	r.navMu.Lock()
	if r.bootstrapped {
		r.navMu.Unlock()
		script = ""
		return errors.New("bootstrap already consumed by this UI host")
	}
	r.bootstrapped = true
	r.uiOrigin = cleanOrigin
	r.allowBlank = false
	r.navMu.Unlock()

	callCtx, cancel := context.WithTimeout(ctx, defaultCallTimeout)
	defer cancel()
	addErr := r.cdp.Call(callCtx, r.mainSessionID, "Page.addScriptToEvaluateOnNewDocument", map[string]any{
		"source":         script,
		"runImmediately": false,
	}, nil)
	script = ""
	if addErr != nil {
		return fmt.Errorf("install pre-document bootstrap script: %w", addErr)
	}
	if err := r.cdp.Call(callCtx, r.mainSessionID, "Page.navigate", map[string]any{
		"url": targetURL,
	}, nil); err != nil {
		return fmt.Errorf("navigate Chromium app window to UI: %w", err)
	}
	return nil
}

func (r *hostRuntime) sendEvent(msg desktop.HostMessage) error {
	r.outMu.Lock()
	defer r.outMu.Unlock()
	return desktop.WriteHostFrame(r.opts.CtrlOut, msg)
}

func (r *hostRuntime) reportFatal(err error) {
	code := ErrCodeBrowserLaunchFailed
	message := err.Error()
	var pErr *PreflightError
	if errors.As(err, &pErr) && pErr != nil {
		if pErr.Code != "" {
			code = pErr.Code
		}
		if pErr.Message != "" {
			message = pErr.Message
		}
	}
	_ = r.sendEvent(desktop.HostMessage{
		Type:    desktop.HostEventError,
		Code:    code,
		Message: message,
	})
	if r.opts.NotifyError != nil {
		notifyCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		r.opts.NotifyError(notifyCtx, "LabexAgent 桌面窗口启动失败", message)
		cancel()
	}
}
