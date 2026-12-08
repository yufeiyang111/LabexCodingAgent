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
	// beforeInstallConn 仅供包内确定性并发测试在 Dial 成功到安装 c.conn 之间注入同步点。
	beforeInstallConn func()
	// syncRunner 是接在同一通道上的同步消息处理器；由 WithSyncRunner 设置。
	syncRunner SyncRunner
	// runnerAttached 记录 syncRunner 当前是否处于 Attach 状态。
	runnerAttached bool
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
		c.conn = nil
		c.sessionTicket = ""
		c.mu.Unlock()
		close(c.stopCh)
		closeWebSocketConn(conn)
	})
}

// DropConnection 关闭当前 socket，让既有读循环执行 Detach 并按原退避规则重连。
// 它不改变 stopped 状态，也不创建新的连接循环。
func (c *Channel) DropConnection() {
	c.mu.Lock()
	conn := c.conn
	c.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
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
// 返回前一定 Detach 已 Attach 的 SyncRunner：Stop、上下文取消与不可恢复关闭
// 都不会走到连接状态回调的断开分支，只靠回调会让 runner 永远保留 sender。
func (c *Channel) Run(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	// 覆盖所有退出方式：任何一条 return 路径都先 Detach，再交还控制权。
	defer c.detachRunner()
	if c.isStopped() || ctx.Err() != nil {
		return nil
	}
	stopWatch := c.watchContext(ctx)
	defer stopWatch()

	backoff := c.config.ReconnectMin
	for {
		if c.isStopped() || ctx.Err() != nil {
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
	conn, err := c.dialConn(ctx, websocketURL(c.config.ServerURL))
	if err != nil {
		return err
	}
	defer conn.Close()

	if c.beforeInstallConn != nil {
		c.beforeInstallConn()
	}

	if err := c.installConn(ctx, conn); err != nil {
		return err
	}
	defer func() {
		c.mu.Lock()
		if c.conn == conn {
			c.conn = nil
			c.sessionTicket = ""
		}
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
	heartbeatExited := make(chan struct{})
	go func() {
		defer close(heartbeatExited)
		c.heartbeatLoop(conn, heartbeatDone)
	}()

	readErr := c.readLoop(conn)
	close(heartbeatDone)
	<-heartbeatExited
	return readErr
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
				// 而不是等下一次读超时；若已主动停止则不打断 Stop 发送关闭帧。
				if !c.isStopped() {
					_ = conn.Close()
				}
				return
			}
		}
	}
}

func (c *Channel) writeJSON(conn *websocket.Conn, value any) error {
	// gorilla/websocket 的写操作不是并发安全的；心跳与业务消息可能同时写。
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped || c.conn == nil || c.conn != conn {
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
