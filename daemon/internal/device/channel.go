// channel.go 是 daemon 的 WSS 长连接：握手、心跳、读循环与重连。
//
// 连接方向永远是 daemon → 云端（规划 §4.7、FR-T-02）。云端永不 inbound，
// 所以这台机器不需要公网 IP、不需要端口映射、不需要 NAT 穿透。
//
// 关闭码分类、退避策略、URL 推导在 closecodes.go；本文件只管连接本身。
package device

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// ChannelConfig 是连接参数。
type ChannelConfig struct {
	// ServerURL 是云端根地址（不含 /api），例如 https://labex.example.com
	// 或开发环境的 http://127.0.0.1:8080。
	ServerURL string
	// Credentials 是配对得到的设备身份。
	Credentials Credentials
	// HeartbeatInterval 是 ping 间隔，默认 30 秒（与服务端一致）。
	HeartbeatInterval time.Duration
	// HandshakeTimeout 是等 hello_ack 的上限，默认 10 秒（与服务端一致）。
	HandshakeTimeout time.Duration
	// ReconnectMin / ReconnectMax 是指数退避区间，默认 1s → 60s。
	ReconnectMin time.Duration
	ReconnectMax time.Duration
	// OnMessage 收到业务消息时调用，可为 nil。
	OnMessage func(messageType string, payload json.RawMessage)
	// OnStateChange 连接状态变化时调用，可为 nil。参数是 ok / revoked / protocol / retry。
	OnStateChange func(state string, detail string)
}

// Channel 是一条可重连的设备长连接。
//
// 它的职责边界：只做"连上、证明身份、保持在线、把消息交给回调"。
// 不解析 sync.batch（那是 internal/sync 的事），不写工作目录。
type Channel struct {
	config ChannelConfig

	mu       sync.Mutex
	conn     *websocket.Conn
	stopped  bool
	stopOnce sync.Once
	stopCh   chan struct{}
	// sessionTicket 只在内存：断连即作废（协议 §1 原则 5）。
	sessionTicket       string
	pendingCounts       int
	pendingWorkspaceIDs []string
}

// NewChannel 创建连接对象。不发起连接——连接由 Run 负责。
func NewChannel(config ChannelConfig) (*Channel, error) {
	if strings.TrimSpace(config.ServerURL) == "" {
		return nil, errors.New("server url is required")
	}
	if config.Credentials.DeviceID == "" || config.Credentials.RefreshToken == "" {
		return nil, errors.New("device credentials are required")
	}
	if config.HeartbeatInterval <= 0 {
		config.HeartbeatInterval = 30 * time.Second
	}
	if config.HandshakeTimeout <= 0 {
		config.HandshakeTimeout = 10 * time.Second
	}
	if config.ReconnectMin <= 0 {
		config.ReconnectMin = time.Second
	}
	if config.ReconnectMax <= 0 {
		config.ReconnectMax = 60 * time.Second
	}
	return &Channel{config: config, stopCh: make(chan struct{})}, nil
}

// Stop 请求停止。可重复调用。
func (c *Channel) Stop() {
	c.stopOnce.Do(func() {
		c.mu.Lock()
		c.stopped = true
		conn := c.conn
		c.mu.Unlock()
		close(c.stopCh)
		if conn != nil {
			_ = conn.WriteControl(websocket.CloseMessage,
				websocket.FormatCloseMessage(websocket.CloseNormalClosure, "client stopping"),
				time.Now().Add(time.Second))
			_ = conn.Close()
		}
	})
}

// SessionTicket 返回当前 session ticket（仅内存，断连后为空）。
func (c *Channel) SessionTicket() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sessionTicket
}

// PendingWorkspaces 返回最近一次 hello_ack 携带的离线待办数与待办 workspace 列表。
func (c *Channel) PendingWorkspaces() (int, []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ids := append([]string(nil), c.pendingWorkspaceIDs...)
	return c.pendingCounts, ids
}

// Send 在当前连接上发一条业务消息（C→S）。
//
// 连接未建立或已断开时返回错误，而不是排队等待：调用方（同步客户端）
// 需要"这次没发出去"这个事实来决定是否重试，静默排队会让它以为已送达。
func (c *Channel) Send(messageType string, payload any) error {
	c.mu.Lock()
	conn := c.conn
	c.mu.Unlock()
	if conn == nil {
		return errors.New("device channel is not connected")
	}
	envelope := map[string]any{
		"id":      newMessageID(),
		"type":    messageType,
		"ts":      time.Now().UnixMilli(),
		"payload": payload,
	}
	return c.writeJSON(conn, envelope)
}

// Run 建立连接并保持，直到 Stop 或被服务端以不可恢复原因关闭。
//
// 返回的错误语义：
//   - nil：正常停止；
//   - ErrDeviceRevoked / ErrProtocolOutOfRange：**不应重连**，需要用户动作；
//   - 其它：Run 内部已经做了退避重连，只有"需要用户干预"的情况才会返回。
func (c *Channel) Run(ctx context.Context) error {
	backoff := c.config.ReconnectMin
	for {
		if c.isStopped() {
			return nil
		}
		err := c.connectOnce(ctx)
		if err == nil || c.isStopped() || ctx.Err() != nil {
			return nil
		}
		// 不可恢复：把原因交回上层，由它决定提示什么。
		if errors.Is(err, ErrDeviceRevoked) || errors.Is(err, ErrProtocolOutOfRange) {
			return err
		}
		if errors.Is(err, ErrPendingConfirm) {
			// 未确认是可恢复的——用户可能正在网页上点确认。但退避要长一些，
			// 否则会在用户操作期间刷一串失败重连。
			c.notify(StatePending, err.Error())
			if !c.sleep(ctx, 10*time.Second) {
				return nil
			}
			continue
		}
		c.notify(StateRetry, err.Error())
		if !c.sleep(ctx, backoff) {
			return nil
		}
		backoff = nextBackoff(backoff, c.config.ReconnectMax)
	}
}

// connectOnce 完成一次"连接 + 握手 + 心跳 + 读循环"，直到断开。
func (c *Channel) connectOnce(ctx context.Context) error {
	url := websocketURL(c.config.ServerURL)
	dialer := websocket.Dialer{
		HandshakeTimeout: c.config.HandshakeTimeout,
		// 不做 Origin 校验：daemon 不是浏览器，服务端也不校验它
		// （凭据在 auth.hello 里交换）。
	}
	conn, response, err := dialer.DialContext(ctx, url, http.Header{})
	if err != nil {
		if response != nil {
			return fmt.Errorf("ws dial %s: http %d", url, response.StatusCode)
		}
		return fmt.Errorf("ws dial %s: %w", url, err)
	}
	defer conn.Close()

	c.mu.Lock()
	c.conn = conn
	c.sessionTicket = ""
	c.pendingCounts = 0
	c.pendingWorkspaceIDs = nil
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.conn = nil
		c.sessionTicket = ""
		c.mu.Unlock()
	}()

	// 分片帧是 JSON 文本帧；协议规定单消息 ≤ 256KB，读端留一点余量。
	conn.SetReadLimit(512 * 1024)

	if err := c.handshake(conn); err != nil {
		return err
	}
	c.notify(StateConnected, "")

	// 心跳与读循环并发：读循环阻塞在 ReadMessage 上，心跳必须自己发。
	heartbeatDone := make(chan struct{})
	go c.heartbeatLoop(conn, heartbeatDone)

	readErr := c.readLoop(conn)
	close(heartbeatDone)
	return readErr
}

// handshake 发 auth.hello 并等 hello_ack。
func (c *Channel) handshake(conn *websocket.Conn) error {
	hello := map[string]any{
		"id":   newMessageID(),
		"type": "auth.hello",
		"ts":   time.Now().UnixMilli(),
		"payload": map[string]any{
			"device_id":        c.config.Credentials.DeviceID,
			"refresh_token":    c.config.Credentials.RefreshToken,
			"protocol_version": protocolVersion,
			"os":               runtimeGOOS(),
			"hostname":         c.config.Credentials.DeviceName,
			"daemon_version":   EffectiveDaemonVersion(),
			"capabilities":     []string{"sync"},
			"client_time":      time.Now().UnixMilli(),
		},
	}
	if err := c.writeJSON(conn, hello); err != nil {
		return fmt.Errorf("send auth.hello: %w", err)
	}

	deadline := time.Now().Add(c.config.HandshakeTimeout)
	_ = conn.SetReadDeadline(deadline)
	defer conn.SetReadDeadline(time.Time{})

	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			// 握手期内服务端可能先发 auth.error 再关闭；关闭码能告诉我们原因。
			return classifyClose(err)
		}
		var envelope struct {
			Type    string          `json:"type"`
			Payload json.RawMessage `json:"payload"`
		}
		if err := json.Unmarshal(raw, &envelope); err != nil {
			continue
		}
		switch envelope.Type {
		case "auth.hello_ack":
			return c.applyHelloAck(envelope.Payload)
		case "auth.error":
			var authErr struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			}
			_ = json.Unmarshal(envelope.Payload, &authErr)
			return errorForAuthCode(authErr.Code, authErr.Message)
		default:
			// 握手期间收到其它类型：忽略，继续等 ack。
			continue
		}
	}
}

// applyHelloAck 记录 session ticket 并按需调整心跳间隔。
func (c *Channel) applyHelloAck(payload json.RawMessage) error {
	var ack struct {
		SessionTicket       string   `json:"session_ticket"`
		SessionTTLMS        int64    `json:"session_ttl_ms"`
		HeartbeatMS         int64    `json:"heartbeat_interval_ms"`
		PendingCounts       int      `json:"pending_counts"`
		PendingWorkspaceIDs []string `json:"pending_workspace_ids"`
	}
	if err := json.Unmarshal(payload, &ack); err != nil {
		return fmt.Errorf("decode hello_ack: %w", err)
	}
	if ack.SessionTicket == "" {
		return errors.New("hello_ack without session_ticket")
	}
	c.mu.Lock()
	c.sessionTicket = ack.SessionTicket
	c.pendingCounts = ack.PendingCounts
	c.pendingWorkspaceIDs = append([]string(nil), ack.PendingWorkspaceIDs...)
	c.mu.Unlock()

	// 心跳间隔取"服务端要求"与"客户端请求"中较小的那个。
	//
	// 服务端下发的是"你至少要这么久发一次，否则我判你离线"；
	// 但客户端可能想发得更勤（穿 NAT 保活、弱网探测）。更勤地发
	// 永远不会违反服务端的要求，只会多几个字节；而直接采用服务端的值
	// 会让"我想 500ms 一次"这类请求完全失效。
	if ack.HeartbeatMS > 0 {
		serverInterval := time.Duration(ack.HeartbeatMS) * time.Millisecond
		if serverInterval < c.config.HeartbeatInterval {
			c.config.HeartbeatInterval = serverInterval
		}
	}
	return nil
}

// readLoop 读到断开为止，把业务消息交给回调。
func (c *Channel) readLoop(conn *websocket.Conn) error {
	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return classifyClose(err)
		}
		var envelope struct {
			Type    string          `json:"type"`
			Payload json.RawMessage `json:"payload"`
		}
		if err := json.Unmarshal(raw, &envelope); err != nil {
			continue
		}
		if envelope.Type == "pong" {
			continue
		}
		if c.config.OnMessage != nil {
			c.config.OnMessage(envelope.Type, envelope.Payload)
		}
	}
}

// heartbeatLoop 定时发 ping。连接关闭时 heartbeatDone 被关闭，循环退出。
func (c *Channel) heartbeatLoop(conn *websocket.Conn, done <-chan struct{}) {
	ticker := time.NewTicker(c.config.HeartbeatInterval)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-c.stopCh:
			return
		case <-ticker.C:
			ping := map[string]any{
				"id":      newMessageID(),
				"type":    "ping",
				"ts":      time.Now().UnixMilli(),
				"payload": map[string]any{"client_time": time.Now().UnixMilli()},
			}
			if err := c.writeJSON(conn, ping); err != nil {
				// 写失败说明连接已坏。关闭它让 readLoop 立刻返回，
				// 而不是等下一次读超时。
				_ = conn.Close()
				return
			}
		}
	}
}

func (c *Channel) writeJSON(conn *websocket.Conn, value any) error {
	// gorilla/websocket 的写操作不是并发安全的；心跳与业务消息可能同时写。
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn == nil {
		return errors.New("connection closed")
	}
	_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return conn.WriteJSON(value)
}

func (c *Channel) isStopped() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stopped
}

// sleep 可被 Stop 与 ctx 打断。返回 false 表示应当退出。
func (c *Channel) sleep(ctx context.Context, duration time.Duration) bool {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-c.stopCh:
		return false
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (c *Channel) notify(state, detail string) {
	if c.config.OnStateChange != nil {
		c.config.OnStateChange(state, detail)
	}
}
