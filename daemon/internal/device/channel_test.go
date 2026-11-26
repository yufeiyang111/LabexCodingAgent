package device

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// fakeCloud 是一个最小可用的设备通道服务端，用来验证客户端的握手与关闭码处理。
//
// 为什么不用真实后端：连接层要验证的是"收到 4401 会不会停止重连"这类
// 协议时序，而真实后端还会牵涉数据库与凭据；用替身能把这些排除掉，
// 让失败只可能来自连接层本身。真实后端联调另有 live-check 程序。
type fakeCloud struct {
	upgrader websocket.Upgrader

	mu             sync.Mutex
	helloPayloads  []map[string]any
	pings          int
	conversations  int
	respondWith    func(conn *websocket.Conn, hello map[string]any) bool
	ticketToReturn string
}

func newFakeCloud(t *testing.T) (*fakeCloud, *httptest.Server) {
	t.Helper()
	cloud := &fakeCloud{
		upgrader:       websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }},
		ticketToReturn: "ticket-1",
	}
	server := httptest.NewServer(http.HandlerFunc(cloud.handle))
	t.Cleanup(server.Close)
	return cloud, server
}

func (c *fakeCloud) handle(writer http.ResponseWriter, request *http.Request) {
	if request.URL.Path != "/api/ws/device" {
		http.NotFound(writer, request)
		return
	}
	conn, err := c.upgrader.Upgrade(writer, request, nil)
	if err != nil {
		return
	}
	defer conn.Close()

	c.mu.Lock()
	c.conversations++
	c.mu.Unlock()

	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var envelope struct {
			Type    string         `json:"type"`
			Payload map[string]any `json:"payload"`
		}
		if err := json.Unmarshal(raw, &envelope); err != nil {
			continue
		}
		if envelope.Type == "auth.hello" {
			c.mu.Lock()
			c.helloPayloads = append(c.helloPayloads, envelope.Payload)
			responder := c.respondWith
			ticket := c.ticketToReturn
			c.mu.Unlock()

			if responder != nil {
				if !responder(conn, envelope.Payload) {
					return
				}
				continue
			}
			ack, _ := json.Marshal(map[string]any{
				"id": "ack-1", "type": "auth.hello_ack",
				"payload": map[string]any{
					"session_ticket":        ticket,
					"session_ttl_ms":        43_200_000,
					"heartbeat_interval_ms": 200,
					"protocol_range":        map[string]int{"min": 1, "max": 1},
				},
			})
			_ = conn.WriteMessage(websocket.TextMessage, ack)
			continue
		}
		if envelope.Type == "ping" {
			c.mu.Lock()
			c.pings++
			c.mu.Unlock()
			pong, _ := json.Marshal(map[string]any{
				"id": "pong-1", "type": "pong",
				"payload": map[string]any{"server_time": time.Now().UnixMilli()},
			})
			_ = conn.WriteMessage(websocket.TextMessage, pong)
		}
	}
}

func (c *fakeCloud) hellos() []map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]map[string]any(nil), c.helloPayloads...)
}

func (c *fakeCloud) pingCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pings
}

func (c *fakeCloud) connectionCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.conversations
}

func testChannel(t *testing.T, serverURL string, onState func(string, string)) *Channel {
	t.Helper()
	channel, err := NewChannel(ChannelConfig{
		ServerURL:         serverURL,
		Credentials:       Credentials{DeviceID: "dev-1", RefreshToken: "tok-1", DeviceName: "TEST"},
		HeartbeatInterval: 100 * time.Millisecond,
		HandshakeTimeout:  2 * time.Second,
		ReconnectMin:      50 * time.Millisecond,
		ReconnectMax:      200 * time.Millisecond,
		OnStateChange:     onState,
	})
	if err != nil {
		t.Fatalf("NewChannel: %v", err)
	}
	return channel
}

// 握手必须发出协议规定的字段，并保存 hello_ack 下发的 session ticket。
func TestChannelHandshakeAndTicket(t *testing.T) {
	cloud, server := newFakeCloud(t)
	channel := testChannel(t, server.URL, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	go func() { _ = channel.Run(ctx) }()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if channel.SessionTicket() != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := channel.SessionTicket(); got != "ticket-1" {
		t.Fatalf("session ticket = %q, want ticket-1", got)
	}
	hellos := cloud.hellos()
	if len(hellos) == 0 {
		t.Fatal("server never received auth.hello")
	}
	hello := hellos[0]
	if hello["device_id"] != "dev-1" || hello["refresh_token"] != "tok-1" {
		t.Fatalf("hello missing credentials: %+v", hello)
	}
	if hello["protocol_version"] != float64(protocolVersion) {
		t.Fatalf("hello protocol_version = %v", hello["protocol_version"])
	}
	channel.Stop()
}

// 心跳必须持续发出：没有它，云端 90 秒后就判离线。
func TestChannelSendsHeartbeat(t *testing.T) {
	cloud, server := newFakeCloud(t)
	channel := testChannel(t, server.URL, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	go func() { _ = channel.Run(ctx) }()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cloud.pingCount() >= 2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if count := cloud.pingCount(); count < 2 {
		t.Fatalf("expected at least 2 heartbeats, got %d", count)
	}
	channel.Stop()
}

// 吊销（4401）必须让 Run 返回 ErrDeviceRevoked，而不是无限重连。
//
// 这是 S4 最关键的一条：如果吊销被当成普通断线，daemon 会一直重连一台
// 已被除名的设备，而用户看到的只是"设备在线"。
func TestChannelStopsOnRevoked(t *testing.T) {
	cloud, server := newFakeCloud(t)
	cloud.respondWith = func(conn *websocket.Conn, hello map[string]any) bool {
		_ = conn.WriteMessage(websocket.TextMessage, []byte(
			`{"id":"e1","type":"auth.error","payload":{"code":"DEVICE_REVOKED","message":"设备已被吊销"}}`))
		_ = conn.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(4401, "device revoked"), time.Now().Add(time.Second))
		return false
	}
	channel := testChannel(t, server.URL, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := channel.Run(ctx)
	if err == nil || !containsErr(err, ErrDeviceRevoked) {
		t.Fatalf("want ErrDeviceRevoked, got %v", err)
	}
	if count := cloud.connectionCount(); count != 1 {
		t.Fatalf("revoked device must not reconnect: %d connections", count)
	}
}

// 未确认（pending）是可恢复的：用户可能正在网页上点确认。
// 但必须报告出来，否则用户只会看到无限重试。
func TestChannelReportsPendingConfirmAndRetries(t *testing.T) {
	cloud, server := newFakeCloud(t)
	cloud.respondWith = func(conn *websocket.Conn, hello map[string]any) bool {
		_ = conn.WriteMessage(websocket.TextMessage, []byte(
			`{"id":"e1","type":"auth.error","payload":{"code":"DEVICE_PENDING_CONFIRM","message":"请在网页确认"}}`))
		_ = conn.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(4403, "pending confirm"), time.Now().Add(time.Second))
		return false
	}
	var states []string
	var mu sync.Mutex
	channel := testChannel(t, server.URL, func(state, detail string) {
		mu.Lock()
		states = append(states, state)
		mu.Unlock()
	})

	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	_ = channel.Run(ctx)

	mu.Lock()
	defer mu.Unlock()
	found := false
	for _, state := range states {
		if state == StatePending {
			found = true
		}
	}
	if !found {
		t.Fatalf("pending state was never reported: %v", states)
	}
}

// 协议不兼容必须停止重连：重试再多次也不会变好，只会刷日志。
func TestChannelStopsOnProtocolOutOfRange(t *testing.T) {
	cloud, server := newFakeCloud(t)
	cloud.respondWith = func(conn *websocket.Conn, hello map[string]any) bool {
		_ = conn.WriteMessage(websocket.TextMessage, []byte(
			`{"id":"e1","type":"auth.error","payload":{"code":"PROTOCOL_OUT_OF_RANGE","message":"请升级"}}`))
		_ = conn.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(4426, "protocol out of range"), time.Now().Add(time.Second))
		return false
	}
	channel := testChannel(t, server.URL, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := channel.Run(ctx)
	if err == nil || !containsErr(err, ErrProtocolOutOfRange) {
		t.Fatalf("want ErrProtocolOutOfRange, got %v", err)
	}
	if count := cloud.connectionCount(); count != 1 {
		t.Fatalf("protocol mismatch must not reconnect: %d connections", count)
	}
}

// 普通断线必须自动重连：服务端重启是常态，不该要求用户手动重启 daemon。
func TestChannelReconnectsAfterOrdinaryDrop(t *testing.T) {
	cloud, server := newFakeCloud(t)
	var once sync.Once
	cloud.respondWith = func(conn *websocket.Conn, hello map[string]any) bool {
		cloud.mu.Lock()
		first := cloud.conversations == 1
		cloud.mu.Unlock()
		if first {
			// 第一次连上后立刻正常关闭，模拟服务端重启。
			once.Do(func() {})
			_ = conn.Close()
			return false
		}
		ack := []byte(`{"id":"ack","type":"auth.hello_ack","payload":{"session_ticket":"ticket-2","session_ttl_ms":1000}}`)
		_ = conn.WriteMessage(websocket.TextMessage, ack)
		return true
	}
	channel := testChannel(t, server.URL, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	go func() { _ = channel.Run(ctx) }()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cloud.connectionCount() >= 2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if count := cloud.connectionCount(); count < 2 {
		t.Fatalf("expected a reconnect after the drop, got %d connections", count)
	}
	channel.Stop()
}

// 未认证连接只接受 auth.hello：如果客户端先发别的，服务端会关闭。
// 这里验证客户端确实第一条就发 hello。
func TestChannelFirstMessageIsAuthHello(t *testing.T) {
	var firstType string
	var mu sync.Mutex
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		conn, err := upgrader.Upgrade(writer, request, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var envelope struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal(raw, &envelope)
		mu.Lock()
		firstType = envelope.Type
		mu.Unlock()
		_ = conn.WriteMessage(websocket.TextMessage,
			[]byte(`{"id":"a","type":"auth.hello_ack","payload":{"session_ticket":"t","session_ttl_ms":1000}}`))
		// 保持一段时间，让 Run 不立即重连。
		time.Sleep(300 * time.Millisecond)
	}))
	defer server.Close()

	channel := testChannel(t, server.URL, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	go func() { _ = channel.Run(ctx) }()

	time.Sleep(200 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if firstType != "auth.hello" {
		t.Fatalf("first message was %q, want auth.hello", firstType)
	}
	channel.Stop()
}
