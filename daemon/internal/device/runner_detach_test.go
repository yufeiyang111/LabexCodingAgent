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

// detachRecorder 记录 SyncRunner 的 Attach / Detach 次序。
type detachRecorder struct {
	mu       sync.Mutex
	attaches int
	detaches int
	// attached / detached 在对应动作发生时收到信号，供测试确定性等待。
	attached chan struct{}
	detached chan struct{}
}

func newDetachRecorder() *detachRecorder {
	return &detachRecorder{
		attached: make(chan struct{}, 8),
		detached: make(chan struct{}, 8),
	}
}

func (r *detachRecorder) Attach(SyncSender) {
	r.mu.Lock()
	r.attaches++
	r.mu.Unlock()
	select {
	case r.attached <- struct{}{}:
	default:
	}
}

func (r *detachRecorder) Detach() {
	r.mu.Lock()
	r.detaches++
	r.mu.Unlock()
	select {
	case r.detached <- struct{}{}:
	default:
	}
}

func (r *detachRecorder) Handle(string, json.RawMessage) error { return nil }

func (r *detachRecorder) counts() (int, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.attaches, r.detaches
}

// startAcknowledgingCloud 起一个完成握手并保持连接的服务端。
func startAcknowledgingCloud(t *testing.T) *httptest.Server {
	t.Helper()
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var env struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(raw, &env) != nil {
				continue
			}
			if env.Type == "auth.hello" {
				_ = conn.WriteMessage(websocket.TextMessage, []byte(
					`{"id":"ack","type":"auth.hello_ack","payload":{"session_ticket":"tk","session_ttl_ms":60000,"heartbeat_interval_ms":30000,"pending_counts":0}}`))
			}
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestChannelStopDetachesAttachedRunner 验证主动 Stop 时已 Attach 的 runner
// 一定会 Detach。
//
// 现状缺陷：Detach 只挂在 OnStateChange 的非 connected 分支上，而 Stop
// 直接关闭连接、不触发状态回调，runner 会一直以为自己还挂着 sender。
func TestChannelStopDetachesAttachedRunner(t *testing.T) {
	srv := startAcknowledgingCloud(t)
	recorder := newDetachRecorder()

	channel, err := NewChannel(ChannelConfig{
		ServerURL:   srv.URL,
		Credentials: Credentials{DeviceID: "dev-1", RefreshToken: "tok"},
	})
	if err != nil {
		t.Fatalf("NewChannel: %v", err)
	}
	channel.WithSyncRunner(recorder)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- channel.Run(ctx) }()

	select {
	case <-recorder.attached:
	case <-time.After(3 * time.Second):
		t.Fatal("通道未完成握手与 Attach")
	}

	attaches, detaches := recorder.counts()
	if attaches != 1 || detaches != 0 {
		t.Fatalf("握手后应恰好 Attach 一次且尚未 Detach，实际 attach=%d detach=%d", attaches, detaches)
	}

	channel.Stop()

	select {
	case <-recorder.detached:
	case <-time.After(3 * time.Second):
		t.Fatal("Channel.Stop 后必须 Detach 已 Attach 的 runner")
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Stop 后 Run 未退出")
	}

	if _, detachCount := recorder.counts(); detachCount != 1 {
		t.Fatalf("Detach 必须恰好执行一次，实际 %d 次", detachCount)
	}
}

// TestChannelContextCancelDetachesAttachedRunner 验证上下文取消退出同样
// Detach，而不是只在连接层状态回调里 Detach。
func TestChannelContextCancelDetachesAttachedRunner(t *testing.T) {
	srv := startAcknowledgingCloud(t)
	recorder := newDetachRecorder()

	channel, err := NewChannel(ChannelConfig{
		ServerURL:   srv.URL,
		Credentials: Credentials{DeviceID: "dev-2", RefreshToken: "tok"},
	})
	if err != nil {
		t.Fatalf("NewChannel: %v", err)
	}
	channel.WithSyncRunner(recorder)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- channel.Run(ctx) }()

	select {
	case <-recorder.attached:
	case <-time.After(3 * time.Second):
		t.Fatal("通道未完成握手与 Attach")
	}

	cancel()

	select {
	case <-recorder.detached:
	case <-time.After(3 * time.Second):
		t.Fatal("上下文取消后必须 Detach 已 Attach 的 runner")
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("上下文取消后 Run 未退出")
	}
}

// TestChannelRunDetachesAfterUnrecoverableClose 验证「已 Attach 后连接被吊销」
// 仍然 Detach。
//
// 服务端先正常握手（runner 借此 Attach），随后用 4401 关闭连接。
func TestChannelRunDetachesAfterUnrecoverableClose(t *testing.T) {
	recorder := newDetachRecorder()
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var env struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(raw, &env) == nil && env.Type == "auth.hello" {
			_ = conn.WriteMessage(websocket.TextMessage, []byte(
				`{"id":"ack","type":"auth.hello_ack","payload":{"session_ticket":"tk","session_ttl_ms":60000,"heartbeat_interval_ms":30000,"pending_counts":0}}`))
		}
		// 等客户端拿到 ack（runner 已 Attach）后立刻以吊销码关闭。
		time.Sleep(100 * time.Millisecond)
		_ = conn.WriteMessage(websocket.CloseMessage,
			websocket.FormatCloseMessage(CloseDeviceRevoked, "revoked"))
	}))
	defer srv.Close()

	channel, err := NewChannel(ChannelConfig{
		ServerURL:   srv.URL,
		Credentials: Credentials{DeviceID: "dev-3", RefreshToken: "tok"},
	})
	if err != nil {
		t.Fatalf("NewChannel: %v", err)
	}
	channel.WithSyncRunner(recorder)

	done := make(chan error, 1)
	go func() { done <- channel.Run(context.Background()) }()

	select {
	case <-recorder.attached:
	case <-time.After(3 * time.Second):
		t.Fatal("通道未完成握手与 Attach")
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("吊销必须返回错误")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("吊销后 Run 未退出")
	}

	select {
	case <-recorder.detached:
	case <-time.After(time.Second):
		t.Fatal("不可恢复关闭后必须 Detach")
	}
}
