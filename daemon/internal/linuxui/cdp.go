package linuxui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

const devToolsWaitPollInterval = 25 * time.Millisecond

var errBrowserExitedEarly = errors.New("browser process exited before DevTools became ready")

// CDPEvent 表示 Chrome DevTools Protocol 推送的异步事件帧。
type CDPEvent struct {
	Method    string
	SessionID string
	Params    json.RawMessage
}

// CDPConn 抽象面向单一浏览器实例的控制信道（实现与单测替身共用）。
type CDPConn interface {
	Call(ctx context.Context, sessionID, method string, params any, result any) error
	Close() error
	Events() <-chan CDPEvent
	Closed() <-chan struct{}
}

// ParseDevToolsActivePort 解析 Chromium 写入临时 profile 目录的 DevToolsActivePort 文件。
func ParseDevToolsActivePort(raw string) (int, string, error) {
	var lines []string
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			lines = append(lines, trimmed)
		}
	}
	if len(lines) < 2 {
		return 0, "", errors.New("incomplete DevToolsActivePort content")
	}
	port, err := strconv.Atoi(lines[0])
	if err != nil || port <= 0 || port > 65535 {
		return 0, "", fmt.Errorf("invalid DevTools port %q", lines[0])
	}
	wsPath := lines[1]
	if !strings.HasPrefix(wsPath, "/") || strings.ContainsAny(wsPath, " \t\r\n") {
		return 0, "", fmt.Errorf("invalid DevTools WebSocket path %q", wsPath)
	}
	return port, wsPath, nil
}

// WaitForDevToolsActivePort 轮询等待临时 profile 目录内的 DevToolsActivePort，并在浏览器早退时立刻中止等待。
func WaitForDevToolsActivePort(ctx context.Context, profileDir string, procDone <-chan struct{}) (int, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	portFile := filepath.Join(profileDir, "DevToolsActivePort")
	ticker := time.NewTicker(devToolsWaitPollInterval)
	defer ticker.Stop()

	for {
		if raw, err := os.ReadFile(portFile); err == nil {
			if port, wsPath, parseErr := ParseDevToolsActivePort(string(raw)); parseErr == nil {
				return port, wsPath, nil
			}
		}
		select {
		case <-procDone:
			return 0, "", errBrowserExitedEarly
		case <-ctx.Done():
			return 0, "", &PreflightError{
				Code:    ErrCodeDevToolsTimeout,
				Message: fmt.Sprintf("等待系统浏览器 CDP 调试端口超时：%v", ctx.Err()),
				Cause:   ctx.Err(),
			}
		case <-ticker.C:
		}
	}
}

type cdpEnvelope struct {
	ID        int64           `json:"id,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
	Method    string          `json:"method,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *cdpRPCError    `json:"error,omitempty"`
}

type cdpRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *cdpRPCError) Error() string {
	return fmt.Sprintf("CDP error (%d): %s", e.Code, e.Message)
}

type wsCDPConn struct {
	conn   *websocket.Conn
	nextID atomic.Int64

	writeMu   sync.Mutex
	pendingMu sync.Mutex
	pending   map[int64]chan cdpEnvelope

	events    chan CDPEvent
	closed    chan struct{}
	closeOnce sync.Once
}

// DialCDP 直连仅监听在 127.0.0.1:<port> 的浏览器 DevTools WebSocket（禁用环境变量代理）。
func DialCDP(ctx context.Context, port int, wsPath string) (CDPConn, error) {
	if port <= 0 || port > 65535 || !strings.HasPrefix(wsPath, "/") {
		return nil, errors.New("invalid loopback CDP target")
	}
	target := url.URL{
		Scheme: "ws",
		Host:   net.JoinHostPort("127.0.0.1", strconv.Itoa(port)),
		Path:   wsPath,
	}
	dialer := &websocket.Dialer{
		Proxy: nil,
		NetDialContext: (&net.Dialer{
			Timeout: 3 * time.Second,
		}).DialContext,
		HandshakeTimeout: 3 * time.Second,
	}
	conn, resp, err := dialer.DialContext(ctx, target.String(), http.Header{})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		return nil, fmt.Errorf("dial Chromium CDP %s: %w", target.Host, err)
	}
	c := &wsCDPConn{
		conn:    conn,
		pending: make(map[int64]chan cdpEnvelope),
		events:  make(chan CDPEvent, 256),
		closed:  make(chan struct{}),
	}
	go c.readLoop()
	return c, nil
}

func (c *wsCDPConn) readLoop() {
	defer func() {
		c.closeOnce.Do(func() {
			close(c.closed)
			_ = c.conn.Close()
		})
		c.pendingMu.Lock()
		for id, ch := range c.pending {
			delete(c.pending, id)
			close(ch)
		}
		c.pendingMu.Unlock()
	}()

	for {
		_, raw, err := c.conn.ReadMessage()
		if err != nil {
			return
		}
		var env cdpEnvelope
		if json.Unmarshal(raw, &env) != nil {
			continue
		}
		if env.ID != 0 {
			c.pendingMu.Lock()
			ch, ok := c.pending[env.ID]
			if ok {
				delete(c.pending, env.ID)
			}
			c.pendingMu.Unlock()
			if ok {
				ch <- env
				close(ch)
			}
			continue
		}
		if env.Method != "" {
			select {
			case c.events <- CDPEvent{Method: env.Method, SessionID: env.SessionID, Params: env.Params}:
			case <-c.closed:
				return
			}
		}
	}
}

func (c *wsCDPConn) Call(ctx context.Context, sessionID, method string, params any, result any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	id := c.nextID.Add(1)
	ch := make(chan cdpEnvelope, 1)

	c.pendingMu.Lock()
	select {
	case <-c.closed:
		c.pendingMu.Unlock()
		return errors.New("CDP connection is closed")
	default:
	}
	c.pending[id] = ch
	c.pendingMu.Unlock()

	req := struct {
		ID        int64  `json:"id"`
		SessionID string `json:"sessionId,omitempty"`
		Method    string `json:"method"`
		Params    any    `json:"params,omitempty"`
	}{
		ID:        id,
		SessionID: sessionID,
		Method:    method,
		Params:    params,
	}

	c.writeMu.Lock()
	writeErr := c.conn.WriteJSON(req)
	c.writeMu.Unlock()
	if writeErr != nil {
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
		return writeErr
	}

	select {
	case env, ok := <-ch:
		if !ok {
			return errors.New("CDP connection closed while waiting for response")
		}
		if env.Error != nil {
			return env.Error
		}
		if result != nil && len(env.Result) > 0 {
			return json.Unmarshal(env.Result, result)
		}
		return nil
	case <-ctx.Done():
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
		return ctx.Err()
	}
}

func (c *wsCDPConn) Events() <-chan CDPEvent { return c.events }
func (c *wsCDPConn) Closed() <-chan struct{} { return c.closed }

func (c *wsCDPConn) Close() error {
	var err error
	c.closeOnce.Do(func() {
		close(c.closed)
		err = c.conn.Close()
	})
	return err
}
