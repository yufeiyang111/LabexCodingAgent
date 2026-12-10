package linuxui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
)

type recordedCDPCall struct {
	SessionID string
	Method    string
	Params    map[string]any
}

type fakeCDPConn struct {
	mu     sync.Mutex
	calls  []recordedCDPCall
	events chan CDPEvent
	closed chan struct{}
	once   sync.Once
	onCall func(sessionID, method string, params map[string]any) (any, error)
}

func newFakeCDPConn() *fakeCDPConn {
	return &fakeCDPConn{
		events: make(chan CDPEvent, 32),
		closed: make(chan struct{}),
	}
}

func (f *fakeCDPConn) Call(_ context.Context, sessionID, method string, params any, result any) error {
	var pmap map[string]any
	if params != nil {
		raw, err := json.Marshal(params)
		if err != nil {
			return err
		}
		_ = json.Unmarshal(raw, &pmap)
	}
	f.mu.Lock()
	f.calls = append(f.calls, recordedCDPCall{SessionID: sessionID, Method: method, Params: pmap})
	cb := f.onCall
	f.mu.Unlock()

	if cb != nil {
		resp, err := cb(sessionID, method, pmap)
		if err != nil {
			return err
		}
		if resp != nil && result != nil {
			raw, err := json.Marshal(resp)
			if err != nil {
				return err
			}
			return json.Unmarshal(raw, result)
		}
		return nil
	}

	switch method {
	case "Target.getTargets":
		if result != nil {
			raw, _ := json.Marshal(map[string]any{
				"targetInfos": []map[string]any{
					{"targetId": "main-page-1", "type": "page", "url": "about:blank"},
				},
			})
			_ = json.Unmarshal(raw, result)
		}
	case "Target.attachToTarget":
		if result != nil {
			raw, _ := json.Marshal(map[string]any{"sessionId": "main-sess-1"})
			_ = json.Unmarshal(raw, result)
		}
	case "Browser.getWindowForTarget":
		if result != nil {
			raw, _ := json.Marshal(map[string]any{"windowId": 77, "bounds": map[string]any{"windowState": "minimized"}})
			_ = json.Unmarshal(raw, result)
		}
	}
	return nil
}

func (f *fakeCDPConn) Close() error {
	f.once.Do(func() { close(f.closed) })
	return nil
}

func (f *fakeCDPConn) Events() <-chan CDPEvent { return f.events }
func (f *fakeCDPConn) Closed() <-chan struct{} { return f.closed }
func (f *fakeCDPConn) emit(ev CDPEvent)        { f.events <- ev }
func (f *fakeCDPConn) snapshot() []recordedCDPCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedCDPCall(nil), f.calls...)
}

type fakeBrowserSession struct {
	cdp        *fakeCDPConn
	done       chan struct{}
	once       sync.Once
	mu         sync.Mutex
	trace      []string
	killBefore bool
}

func newFakeBrowserSession() *fakeBrowserSession {
	return &fakeBrowserSession{
		cdp:  newFakeCDPConn(),
		done: make(chan struct{}),
	}
}

func (b *fakeBrowserSession) CDP() CDPConn          { return b.cdp }
func (b *fakeBrowserSession) Wait() error           { <-b.done; return nil }
func (b *fakeBrowserSession) Done() <-chan struct{} { return b.done }
func (b *fakeBrowserSession) Stderr() string        { return "" }
func (b *fakeBrowserSession) KillAndWait(time.Duration) error {
	b.mu.Lock()
	b.trace = append(b.trace, "kill")
	b.mu.Unlock()
	b.once.Do(func() { close(b.done) })
	return nil
}
func (b *fakeBrowserSession) CleanupProfile() error {
	select {
	case <-b.done:
		b.mu.Lock()
		b.killBefore = true
		b.trace = append(b.trace, "cleanup")
		b.mu.Unlock()
		return nil
	default:
		b.mu.Lock()
		b.trace = append(b.trace, "cleanup_before_exit")
		b.mu.Unlock()
		return errors.New("cleanup called before browser exit")
	}
}

func TestRunHostBootstrapActivateNavigationWindowCloseOrder(t *testing.T) {
	sess := newFakeBrowserSession()
	ctrlInR, ctrlInW := io.Pipe()
	ctrlOutR, ctrlOutW := io.Pipe()

	var extMu sync.Mutex
	var openedExternal []string

	errCh := make(chan error, 1)
	go func() {
		errCh <- RunHost(context.Background(), RunOptions{
			CtrlIn:  ctrlInR,
			CtrlOut: ctrlOutW,
			StartBrowser: func(context.Context) (BrowserSession, error) {
				return sess, nil
			},
			OpenExternal: func(target string) error {
				extMu.Lock()
				openedExternal = append(openedExternal, target)
				extMu.Unlock()
				return nil
			},
			NotifyError: func(context.Context, string, string) {},
		})
	}()

	readyMsg, err := desktop.ReadHostFrame(ctrlOutR)
	if err != nil {
		t.Fatalf("ReadHostFrame ready: %v", err)
	}
	if readyMsg.Type != desktop.HostEventReady {
		t.Fatalf("first event = %q, want ready", readyMsg.Type)
	}

	const uiOrigin = "http://127.0.0.1:43888"
	const uiURL = uiOrigin + "/"
	const bootToken = "secret-boot-xyz"
	if err := desktop.WriteHostFrame(ctrlInW, desktop.HostMessage{
		Type:   desktop.HostCommandBootstrap,
		Origin: uiOrigin,
		URL:    uiURL,
		Token:  bootToken,
	}); err != nil {
		t.Fatalf("WriteHostFrame bootstrap: %v", err)
	}
	if err := desktop.WriteHostFrame(ctrlInW, desktop.HostMessage{Type: desktop.HostCommandActivate}); err != nil {
		t.Fatalf("WriteHostFrame activate: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		calls := sess.cdp.snapshot()
		hasActivate := false
		for _, c := range calls {
			if c.Method == "Target.activateTarget" {
				hasActivate = true
				break
			}
		}
		if hasActivate {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	calls := sess.cdp.snapshot()
	injectIdx, navIdx, restoreIdx, activateIdx := -1, -1, -1, -1
	for i, c := range calls {
		switch c.Method {
		case "Page.addScriptToEvaluateOnNewDocument":
			injectIdx = i
			src, _ := c.Params["source"].(string)
			if !strings.Contains(src, "window.location.origin !== expectedOrigin") || !strings.Contains(src, bootToken) {
				t.Fatalf("pre-document script invalid: %s", src)
			}
		case "Page.navigate":
			if navIdx == -1 {
				navIdx = i
				u, _ := c.Params["url"].(string)
				if u != uiURL || strings.Contains(u, bootToken) {
					t.Fatalf("Page.navigate url=%q must be exact uiURL without token", u)
				}
			}
		case "Browser.setWindowBounds":
			restoreIdx = i
		case "Target.activateTarget":
			activateIdx = i
		}
	}
	if injectIdx < 0 || navIdx < 0 || injectIdx > navIdx {
		t.Fatalf("must inject pre-document script before Page.navigate: inject=%d nav=%d calls=%+v", injectIdx, navIdx, calls)
	}
	if restoreIdx < 0 || activateIdx < 0 || restoreIdx > activateIdx {
		t.Fatalf("activate must restore minimized window then Target.activateTarget: restore=%d activate=%d", restoreIdx, activateIdx)
	}

	// Trigger Fetch.requestPaused and Page.windowOpen policy tests.
	mustEmit := func(ev CDPEvent) { sess.cdp.emit(ev) }
	rawAllow, _ := json.Marshal(map[string]any{"requestId": "r-allow", "request": map[string]any{"url": uiOrigin + "/index.html"}})
	mustEmit(CDPEvent{Method: "Fetch.requestPaused", SessionID: "main-sess-1", Params: rawAllow})
	rawDenyExt, _ := json.Marshal(map[string]any{"requestId": "r-deny-ext", "request": map[string]any{"url": "https://evil.example/"}})
	mustEmit(CDPEvent{Method: "Fetch.requestPaused", SessionID: "main-sess-1", Params: rawDenyExt})
	rawDenyLocalhost, _ := json.Marshal(map[string]any{"requestId": "r-deny-lh", "request": map[string]any{"url": "http://localhost:43888/"}})
	mustEmit(CDPEvent{Method: "Fetch.requestPaused", SessionID: "main-sess-1", Params: rawDenyLocalhost})

	rawPopScript, _ := json.Marshal(map[string]any{"url": "https://evil.example/auto", "userGesture": false})
	mustEmit(CDPEvent{Method: "Page.windowOpen", SessionID: "main-sess-1", Params: rawPopScript})
	rawPopBadScheme, _ := json.Marshal(map[string]any{"url": "file:///etc/passwd", "userGesture": true})
	mustEmit(CDPEvent{Method: "Page.windowOpen", SessionID: "main-sess-1", Params: rawPopBadScheme})
	rawPopUser, _ := json.Marshal(map[string]any{"url": "https://github.com/yufeiyang111/LabexCodingAgent/releases", "userGesture": true})
	mustEmit(CDPEvent{Method: "Page.windowOpen", SessionID: "main-sess-1", Params: rawPopUser})
	rawSecondTarget, _ := json.Marshal(map[string]any{"targetInfo": map[string]any{"targetId": "popup-2", "type": "page", "url": "https://github.com/"}})
	mustEmit(CDPEvent{Method: "Target.targetCreated", Params: rawSecondTarget})

	// Wait for Target.closeTarget and Fetch replies before closing main window.
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		var sawContinue, sawFailExt, sawFailLH, sawClosePopup bool
		for _, c := range sess.cdp.snapshot() {
			switch c.Method {
			case "Fetch.continueRequest":
				if c.Params["requestId"] == "r-allow" {
					sawContinue = true
				}
			case "Fetch.failRequest":
				if c.Params["requestId"] == "r-deny-ext" {
					sawFailExt = true
				}
				if c.Params["requestId"] == "r-deny-lh" {
					sawFailLH = true
				}
			case "Target.closeTarget":
				if c.Params["targetId"] == "popup-2" {
					sawClosePopup = true
				}
			}
		}
		if sawContinue && sawFailExt && sawFailLH && sawClosePopup {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	extMu.Lock()
	gotExt := append([]string(nil), openedExternal...)
	extMu.Unlock()
	if len(gotExt) != 1 || gotExt[0] != "https://github.com/yufeiyang111/LabexCodingAgent/releases" {
		t.Fatalf("unexpected external URLs opened: %v", gotExt)
	}

	// Simulate closing main Chromium window via Target.targetDestroyed.
	rawClosed, _ := json.Marshal(map[string]any{"targetId": "main-page-1"})
	mustEmit(CDPEvent{Method: "Target.targetDestroyed", Params: rawClosed})
	_ = ctrlInW.Close()
	_ = ctrlOutR.Close()

	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("RunHost returned error on clean close: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("RunHost did not exit after Target.targetDestroyed")
	}
	sess.mu.Lock()
	trace := strings.Join(sess.trace, "->")
	killBefore := sess.killBefore
	sess.mu.Unlock()
	if !killBefore || trace != "kill->cleanup" {
		t.Fatalf("cleanup must happen strictly after kill/exit, got trace=%q killBefore=%v", trace, killBefore)
	}
}

func TestRunHostPreflightFailureSendsHostErrorAndNotifies(t *testing.T) {
	var outBuf bytes.Buffer
	var notifiedTitle, notifiedBody string
	err := RunHost(context.Background(), RunOptions{
		CtrlIn:  strings.NewReader(""),
		CtrlOut: &outBuf,
		StartBrowser: func(context.Context) (BrowserSession, error) {
			return nil, &PreflightError{
				Code:    ErrCodeBrowserMissing,
				Message: "请安装 chromium 后重试",
			}
		},
		NotifyError: func(_ context.Context, title, body string) {
			notifiedTitle = title
			notifiedBody = body
		},
	})
	if err == nil {
		t.Fatal("RunHost must return non-nil error when browser startup fails")
	}
	msg, readErr := desktop.ReadHostFrame(&outBuf)
	if readErr != nil {
		t.Fatalf("ReadHostFrame error frame: %v", readErr)
	}
	if msg.Type != desktop.HostEventError || msg.Code != ErrCodeBrowserMissing || !strings.Contains(msg.Message, "chromium") {
		t.Fatalf("unexpected host_error frame: %#v", msg)
	}
	if notifiedTitle == "" || !strings.Contains(notifiedBody, "chromium") {
		t.Fatalf("desktop notifier was not called properly: title=%q body=%q", notifiedTitle, notifiedBody)
	}
}
