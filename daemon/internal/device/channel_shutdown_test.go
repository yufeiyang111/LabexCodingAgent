package device

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type shutdownCloud struct {
	upgrader websocket.Upgrader

	skipAck bool

	mu          sync.Mutex
	connections int
	messages    []string

	acceptedCh  chan struct{}
	helloSeenCh chan struct{}
	pingSeenCh  chan struct{}
	closedCh    chan error
}

func newShutdownCloud(t *testing.T, skipAck bool) (*shutdownCloud, *httptest.Server) {
	t.Helper()
	sc := &shutdownCloud{
		upgrader:    websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }},
		skipAck:     skipAck,
		acceptedCh:  make(chan struct{}, 8),
		helloSeenCh: make(chan struct{}, 8),
		pingSeenCh:  make(chan struct{}, 32),
		closedCh:    make(chan error, 8),
	}
	srv := httptest.NewServer(http.HandlerFunc(sc.serveHTTP))
	t.Cleanup(srv.Close)
	return sc, srv
}

func (sc *shutdownCloud) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/api/ws/device" {
		http.NotFound(w, r)
		return
	}
	conn, err := sc.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()

	sc.mu.Lock()
	sc.connections++
	sc.mu.Unlock()
	sc.acceptedCh <- struct{}{}

	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			sc.closedCh <- err
			return
		}
		var env struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(raw, &env) != nil {
			continue
		}
		sc.mu.Lock()
		sc.messages = append(sc.messages, env.Type)
		sc.mu.Unlock()

		switch env.Type {
		case "auth.hello":
			sc.helloSeenCh <- struct{}{}
			if sc.skipAck {
				continue
			}
			_ = conn.WriteMessage(websocket.TextMessage, []byte(
				`{"id":"ack-1","type":"auth.hello_ack","payload":{"session_ticket":"tk-stop","session_ttl_ms":60000,"heartbeat_interval_ms":40}}`))
		case "ping":
			select {
			case sc.pingSeenCh <- struct{}{}:
			default:
			}
			_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"id":"p-1","type":"pong","payload":{}}`))
		}
	}
}

func (sc *shutdownCloud) connCount() int {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return sc.connections
}

func (sc *shutdownCloud) msgList() []string {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return append([]string(nil), sc.messages...)
}

func waitSignal(t *testing.T, ch <-chan struct{}, timeout time.Duration, desc string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(timeout):
		t.Fatalf("timed out waiting for %s", desc)
	}
}

func TestChannelCancelWhileConnectedClosesConnAndReturnsNilNoReconnect(t *testing.T) {
	cloud, srv := newShutdownCloud(t, false)

	connectedCh := make(chan struct{}, 2)
	var retried atomic.Bool
	ch := testChannel(t, srv.URL, func(state, detail string) {
		switch state {
		case StateConnected:
			select {
			case connectedCh <- struct{}{}:
			default:
			}
		case StateRetry, StatePending:
			retried.Store(true)
		}
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	runErrCh := make(chan error, 1)
	go func() {
		runErrCh <- ch.Run(ctx)
	}()

	waitSignal(t, connectedCh, 2*time.Second, "StateConnected")
	waitSignal(t, cloud.pingSeenCh, 2*time.Second, "first heartbeat ping")

	// 只取消 context（不调用 Stop），模拟 SIGTERM/SIGINT 取消信号 ctx。
	cancel()

	select {
	case err := <-runErrCh:
		if err != nil {
			t.Fatalf("Channel.Run(ctx) on cancel = %v, want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Channel.Run(ctx) blocked after context cancellation in connected state")
	}

	select {
	case <-cloud.closedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("server did not observe websocket close after context cancellation")
	}

	if got := cloud.connCount(); got != 1 {
		t.Fatalf("unexpected reconnect after cancel: connections = %d, want 1", got)
	}
	if retried.Load() {
		t.Fatal("cancelled channel must not enter retry state")
	}
	if ch.SessionTicket() != "" {
		t.Fatalf("session ticket not cleared after shutdown: %q", ch.SessionTicket())
	}
	if err := ch.Send("ping", map[string]any{}); err == nil {
		t.Fatal("Send should fail after channel connection shutdown")
	}
}

func TestChannelCancelDuringHandshakeClosesConnAndReturnsNil(t *testing.T) {
	cloud, srv := newShutdownCloud(t, true)
	ch, err := NewChannel(ChannelConfig{
		ServerURL:         srv.URL,
		Credentials:       Credentials{DeviceID: "dev-hs", RefreshToken: "tok-hs", DeviceName: "HS"},
		HandshakeTimeout:  5 * time.Second,
		HeartbeatInterval: 100 * time.Millisecond,
		ReconnectMin:      50 * time.Millisecond,
		ReconnectMax:      200 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewChannel: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	runErrCh := make(chan error, 1)
	go func() {
		runErrCh <- ch.Run(ctx)
	}()

	waitSignal(t, cloud.helloSeenCh, 2*time.Second, "auth.hello on server")
	cancel()

	select {
	case runErr := <-runErrCh:
		if runErr != nil {
			t.Fatalf("Channel.Run(ctx) during handshake cancel = %v, want nil", runErr)
		}
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("Channel.Run(ctx) waited for handshake timeout instead of aborting on cancel")
	}

	select {
	case <-cloud.closedCh:
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("server did not observe close after handshake cancellation")
	}
	if got := cloud.connCount(); got != 1 {
		t.Fatalf("connections = %d, want 1", got)
	}
}

func TestChannelCancelOrStopRaceBetweenDialAndConnInstall(t *testing.T) {
	cases := []struct {
		name      string
		triggerFn func(cancel context.CancelFunc, ch *Channel)
	}{
		{
			name: "stop_before_conn_install",
			triggerFn: func(_ context.CancelFunc, ch *Channel) {
				ch.Stop()
			},
		},
		{
			name: "cancel_ctx_before_conn_install",
			triggerFn: func(cancel context.CancelFunc, _ *Channel) {
				cancel()
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cloud, srv := newShutdownCloud(t, false)
			ch := testChannel(t, srv.URL, nil)

			dialedCh := make(chan struct{})
			releaseCh := make(chan struct{})
			var hookOnce sync.Once
			ch.beforeInstallConn = func() {
				hookOnce.Do(func() {
					close(dialedCh)
					<-releaseCh
				})
			}

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			runErrCh := make(chan error, 1)
			go func() {
				runErrCh <- ch.Run(ctx)
			}()

			waitSignal(t, cloud.acceptedCh, 2*time.Second, "websocket accepted")
			waitSignal(t, dialedCh, 2*time.Second, "dial finished before c.conn install")

			// 在 c.conn 尚未赋值时触发 Stop 或 cancel，再放行安装路径。
			tc.triggerFn(cancel, ch)
			close(releaseCh)

			select {
			case err := <-runErrCh:
				if err != nil {
					t.Fatalf("Run(ctx) = %v, want nil", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("Run(ctx) hung when cancelled between Dial and conn install")
			}

			select {
			case <-cloud.closedCh:
			case <-time.After(2 * time.Second):
				t.Fatal("dialed socket leaked open instead of being closed")
			}

			if msgs := cloud.msgList(); len(msgs) != 0 {
				t.Fatalf("expected no auth.hello after pre-install cancel/stop, got %v", msgs)
			}
			if err := ch.Send("ping", nil); err == nil {
				t.Fatal("c.conn must remain nil after pre-install cancel/stop")
			}
		})
	}
}

func TestChannelShutdownIdempotentAndNoGoroutineLeak(t *testing.T) {
	// 先做一次预热，排除 netpoll/runtime 一次性系统协程基线漂移。
	{
		_, warmSrv := newShutdownCloud(t, false)
		warmCh := testChannel(t, warmSrv.URL, nil)
		wCtx, wCancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- warmCh.Run(wCtx) }()
		time.Sleep(50 * time.Millisecond)
		wCancel()
		warmCh.Stop()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("warmup Run did not exit")
		}
		warmSrv.Close()
	}

	time.Sleep(50 * time.Millisecond)
	baseline := runtime.NumGoroutine()

	cloud, srv := newShutdownCloud(t, false)
	connectedCh := make(chan struct{}, 2)
	ch := testChannel(t, srv.URL, func(state, _ string) {
		if state == StateConnected {
			select {
			case connectedCh <- struct{}{}:
			default:
			}
		}
	})

	ctx, cancel := context.WithCancel(context.Background())
	runErrCh := make(chan error, 1)
	go func() {
		runErrCh <- ch.Run(ctx)
	}()

	waitSignal(t, connectedCh, 2*time.Second, "StateConnected")
	waitSignal(t, cloud.pingSeenCh, 2*time.Second, "ping while connected")

	cancel()
	select {
	case err := <-runErrCh:
		if err != nil {
			t.Fatalf("Run(ctx) = %v, want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run(ctx) did not exit on cancel")
	}

	// Stop 与二次取消均必须幂等且不 panic。
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cancel()
			ch.Stop()
		}()
	}
	wg.Wait()
	srv.Close()

	deadline := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= baseline {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("goroutine leak after shutdown: baseline=%d, now=%d", baseline, runtime.NumGoroutine())
}
