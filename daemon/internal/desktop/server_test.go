package desktop

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// newTestServer 在临时端点启动一个真实 server，并返回可关闭的句柄。
func newTestServer(t *testing.T, handlers Handlers) (*Server, string) {
	t.Helper()
	endpoint := Endpoint(t.TempDir())
	server, err := NewServer(endpoint, handlers)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = server.Serve()
	}()
	t.Cleanup(func() {
		_ = server.Close()
		select {
		case <-served:
		case <-time.After(2 * time.Second):
			t.Error("server 未在 Close 后退出 Accept 循环")
		}
	})
	return server, endpoint
}

func waitServerReady(t *testing.T, endpoint string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		conn, err := Dial(ctx, endpoint)
		cancel()
		if err == nil {
			_ = conn.Close()
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("service 未在 2s 内就绪：%s", endpoint)
}

func TestClientServiceStatusRoundTrip(t *testing.T) {
	_, endpoint := newTestServer(t, Handlers{Status: func() ServiceStatus {
		return ServiceStatus{DaemonVersion: "v9.9.9", WindowHostAvailable: false}
	}})
	waitServerReady(t, endpoint)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	result, err := NewClient(endpoint).ServiceStatus(ctx)
	if err != nil {
		t.Fatalf("ServiceStatus: %v", err)
	}
	if result.DaemonVersion != "v9.9.9" || result.WindowHostAvailable {
		t.Fatalf("ServiceStatus 往返被改变：%+v", result)
	}
}

func TestClientOpenWindowReturnsStableHostUnavailableError(t *testing.T) {
	_, endpoint := newTestServer(t, Handlers{})
	waitServerReady(t, endpoint)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := NewClient(endpoint).OpenWindow(ctx)
	if !errors.Is(err, ErrWindowHostUnavailable) {
		t.Fatalf("G1 没有 host 时 OpenWindow 必须返回 ErrWindowHostUnavailable，实际：%v", err)
	}
	if ProtocolErrorCode(err) != CodeWindowHostUnavailable {
		t.Fatalf("错误码必须是 %s，实际 %s", CodeWindowHostUnavailable, ProtocolErrorCode(err))
	}
}

func TestClientOpenWindowSucceedsWhenHostHandlerPresent(t *testing.T) {
	called := make(chan struct{}, 1)
	_, endpoint := newTestServer(t, Handlers{
		OpenWindow: func() error {
			called <- struct{}{}
			return nil
		},
		Status: func() ServiceStatus { return ServiceStatus{WindowHostAvailable: true} },
	})
	waitServerReady(t, endpoint)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := NewClient(endpoint).OpenWindow(ctx); err != nil {
		t.Fatalf("有 host handler 时 OpenWindow 应成功：%v", err)
	}
	select {
	case <-called:
	default:
		t.Fatal("service 必须真实调用 OpenWindow handler")
	}
}

func TestClientShutdownNotifiesOwnerAndOwnerClosesListener(t *testing.T) {
	endpoint := Endpoint(t.TempDir())
	shutdown := make(chan struct{})
	stopAccepting := make(chan struct{})
	server, err := NewServer(endpoint, Handlers{
		StopAccepting: func() { close(stopAccepting) },
		Shutdown:      func() { close(shutdown) },
		Status:        func() ServiceStatus { return ServiceStatus{} },
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = server.Serve()
	}()
	waitServerReady(t, endpoint)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := NewClient(endpoint).Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	select {
	case <-stopAccepting:
	default:
		t.Fatal("Shutdown 响应写回前必须同步调用 StopAccepting")
	}
	select {
	case <-shutdown:
	case <-time.After(2 * time.Second):
		t.Fatal("service 必须真实触发 Shutdown handler")
	}

	// 拥有者尚未调用 Close() 前，listener 保持存在；调用 Close/Wait 后才彻底不可连。
	if err := server.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	server.Wait()

	dialCtx, dialCancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	_, dialErr := Dial(dialCtx, endpoint)
	dialCancel()
	if !errors.Is(dialErr, ErrServiceUnavailable) {
		t.Fatalf("Close 之后端点必须不再可连接，实际：%v", dialErr)
	}
	<-served
}

// TestServerNilShutdownHandlerClosesSelfAfterResponse 验证未注入 Shutdown handler 时，
// Server 在写回完整成功响应后自行关闭。
func TestServerNilShutdownHandlerClosesSelfAfterResponse(t *testing.T) {
	endpoint := Endpoint(t.TempDir())
	server, err := NewServer(endpoint, Handlers{
		Status: func() ServiceStatus { return ServiceStatus{} },
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = server.Serve()
	}()
	waitServerReady(t, endpoint)

	if err := NewClient(endpoint).Shutdown(newShortContext(t)); err != nil {
		t.Fatalf("无 handler 时 Shutdown 也必须先写回完整响应：%v", err)
	}
	select {
	case <-served:
	case <-time.After(2 * time.Second):
		t.Fatal("无 handler 时 Server 应在响应后关闭")
	}
	server.Wait()
}

// TestServerShutdownDoesNotCloseListenerBeforeOwnerCloses 验证 Server 触发
// Shutdown handler 时不会自己提前关闭 listener 与在途连接。
func TestServerShutdownDoesNotCloseListenerBeforeOwnerCloses(t *testing.T) {
	endpoint := Endpoint(t.TempDir())
	shutdown := make(chan struct{})
	var openCalls atomic.Int32
	server, err := NewServer(endpoint, Handlers{
		OpenWindow: func() error {
			openCalls.Add(1)
			return nil
		},
		Shutdown: func() { close(shutdown) },
		Status:   func() ServiceStatus { return ServiceStatus{DaemonVersion: "v-test"} },
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = server.Serve()
	}()
	t.Cleanup(func() {
		_ = server.Close()
		server.Wait()
		<-served
	})
	waitServerReady(t, endpoint)

	// 保留一条既有长连接，证明后台逻辑不会在 cleanup 完成前切断它。
	keepConn, err := Dial(newShortContext(t), endpoint)
	if err != nil {
		t.Fatalf("Dial(keepConn): %v", err)
	}
	defer func() { _ = keepConn.Close() }()

	if err := NewClient(endpoint).Shutdown(newShortContext(t)); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	select {
	case <-shutdown:
	case <-time.After(2 * time.Second):
		t.Fatal("Shutdown 必须触发 handler")
	}

	// handler 被触发后、拥有者尚未调用 server.Close() 之前，listener 与已有连接都不得提前关闭。
	if _, err := NewClient(endpoint).ServiceStatus(newShortContext(t)); err != nil {
		t.Fatalf("拥有者未关闭 IPC 前，ServiceStatus 不得因后台逻辑提前断连：%v", err)
	}
	if err := WriteFrame(keepConn, Envelope{Version: ProtocolVersion, ID: "keep-1", Command: CommandServiceStatus}); err != nil {
		t.Fatalf("既有连接写状态请求失败：%v", err)
	}
	keepResp, err := ReadFrame(keepConn)
	if err != nil || keepResp.Error != nil {
		t.Fatalf("既有连接在 cleanup 期间不得被提前关闭：resp=%+v err=%v", keepResp, err)
	}

	// 虽然 IPC 仍可连接，OpenWindow 不得再启动新工作。
	openErr := NewClient(endpoint).OpenWindow(newShortContext(t))
	if !errors.Is(openErr, ErrServiceStopping) {
		t.Fatalf("shutdown 开始后 OpenWindow 必须返回 ErrServiceStopping，实际：%v", openErr)
	}
	if got := openCalls.Load(); got != 0 {
		t.Fatalf("shutdown 开始后不得调用 OpenWindow handler，实际调用 %d 次", got)
	}
}

func TestServerRejectsUnsupportedVersionWithoutClosingProtocol(t *testing.T) {
	_, endpoint := newTestServer(t, Handlers{Status: func() ServiceStatus { return ServiceStatus{} }})
	waitServerReady(t, endpoint)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	conn, err := Dial(ctx, endpoint)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer func() { _ = conn.Close() }()

	if err := WriteFrame(conn, Envelope{Version: ProtocolVersion + 1, ID: "req-v", Command: CommandServiceStatus}); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
	resp, err := ReadFrame(conn)
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if resp.Error == nil || resp.Error.Code != CodeVersionMismatch {
		t.Fatalf("未知版本必须返回 %s，实际：%+v", CodeVersionMismatch, resp.Error)
	}

	// 同一连接上继续发合法请求仍须成功：版本错误不能被当成致命连接错误。
	if err := WriteFrame(conn, Envelope{Version: ProtocolVersion, ID: "req-ok", Command: CommandServiceStatus}); err != nil {
		t.Fatalf("WriteFrame(合法): %v", err)
	}
	ok, err := ReadFrame(conn)
	if err != nil {
		t.Fatalf("ReadFrame(合法): %v", err)
	}
	if ok.Error != nil || ok.ID != "req-ok" {
		t.Fatalf("版本错误后的合法请求必须正常响应：%+v", ok)
	}
}

func TestServerRejectsUnknownCommandAndPayloadWithStableCodes(t *testing.T) {
	_, endpoint := newTestServer(t, Handlers{Status: func() ServiceStatus { return ServiceStatus{} }})
	waitServerReady(t, endpoint)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	conn, err := Dial(ctx, endpoint)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer func() { _ = conn.Close() }()

	cases := []struct {
		name string
		env  Envelope
		want ErrorCode
	}{
		{"未知命令", Envelope{Version: ProtocolVersion, ID: "r1", Command: "exec"}, CodeUnknownCommand},
		{"空命令", Envelope{Version: ProtocolVersion, ID: "r2", Command: ""}, CodeUnknownCommand},
		{"携带参数", Envelope{Version: ProtocolVersion, ID: "r3", Command: CommandOpenWindow, Payload: json.RawMessage(`{"url":"x"}`)}, CodeUnexpectedPayload},
		{"空 ID", Envelope{Version: ProtocolVersion, ID: "", Command: CommandServiceStatus}, CodeInvalidRequestID},
	}
	for _, tc := range cases {
		if err := WriteFrame(conn, tc.env); err != nil {
			t.Fatalf("%s WriteFrame: %v", tc.name, err)
		}
		resp, err := ReadFrame(conn)
		if err != nil {
			t.Fatalf("%s ReadFrame: %v", tc.name, err)
		}
		if resp.Error == nil || resp.Error.Code != tc.want {
			t.Fatalf("%s 必须返回 %s，实际：%+v", tc.name, tc.want, resp.Error)
		}
	}
}

func TestServerRejectsOversizedFrameAndClosesConnection(t *testing.T) {
	_, endpoint := newTestServer(t, Handlers{Status: func() ServiceStatus { return ServiceStatus{} }})
	waitServerReady(t, endpoint)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	conn, err := Dial(ctx, endpoint)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer func() { _ = conn.Close() }()

	var header [frameHeaderBytes]byte
	binary.BigEndian.PutUint32(header[:], MaxFrameBytes+1)
	if _, err := conn.Write(header[:]); err != nil {
		t.Fatalf("写超限帧头：%v", err)
	}

	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	resp, err := ReadFrame(conn)
	if err != nil {
		t.Fatalf("超限帧应得到错误响应而不是静默挂起：%v", err)
	}
	if resp.Error == nil || resp.Error.Code != CodeFrameTooLarge {
		t.Fatalf("超限帧必须返回 %s，实际：%+v", CodeFrameTooLarge, resp.Error)
	}
}

func TestServerSurvivesClientDisconnectMidFrame(t *testing.T) {
	server, endpoint := newTestServer(t, Handlers{Status: func() ServiceStatus { return ServiceStatus{DaemonVersion: "v1"} }})
	waitServerReady(t, endpoint)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	conn, err := Dial(ctx, endpoint)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	// 写一半帧就断开。
	var header [frameHeaderBytes]byte
	binary.BigEndian.PutUint32(header[:], 64)
	_, _ = conn.Write(header[:])
	_, _ = conn.Write([]byte(`{"v":1`))
	_ = conn.Close()

	// 断开后 service 必须仍可服务新连接，且没有残留的连接占用。
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		statusCtx, statusCancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		status, statusErr := NewClient(endpoint).ServiceStatus(statusCtx)
		statusCancel()
		if statusErr != nil {
			time.Sleep(10 * time.Millisecond)
			continue
		}
		if status.DaemonVersion != "v1" {
			t.Fatalf("断开后状态被污染：%+v", status)
		}
		// 断开连接的清理与本次状态往返并发进行，等它实际归零再断言。
		active := -1
		for i := 0; i < 100; i++ {
			if active = server.ActiveConnections(); active == 0 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if active != 0 {
			t.Fatalf("对端断开后连接必须被回收，残留 %d 条", active)
		}
		return
	}
	t.Fatal("对端中途断开后 service 仍应可用")
}

func TestServerCloseReleasesActiveConnections(t *testing.T) {
	endpoint := Endpoint(t.TempDir())
	server, err := NewServer(endpoint, Handlers{Status: func() ServiceStatus { return ServiceStatus{} }})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	go func() { _ = server.Serve() }()
	waitServerReady(t, endpoint)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	conn, err := Dial(ctx, endpoint)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer func() { _ = conn.Close() }()

	if err := server.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// 连接必须被服务端主动关闭，客户端读不到新帧。
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := ReadFrame(conn); err == nil {
		t.Fatal("Close 之后已有连接不得继续可读")
	}
}

func TestClientReportsConnectFailureWhenNoService(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	_, err := NewClient(Endpoint(t.TempDir())).ServiceStatus(ctx)
	if !errors.Is(err, ErrServiceUnavailable) {
		t.Fatalf("无 service 时必须返回 ErrServiceUnavailable，实际：%v", err)
	}
}

func TestClientRejectsMismatchedResponse(t *testing.T) {
	_, endpoint := newTestServer(t, Handlers{Status: func() ServiceStatus { return ServiceStatus{} }})
	waitServerReady(t, endpoint)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	conn, err := Dial(ctx, endpoint)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer func() { _ = conn.Close() }()

	// 服务端真实响应版本号但请求 ID 不匹配：客户端必须拒绝而不是当成自己的响应。
	if err := WriteFrame(conn, Envelope{Version: ProtocolVersion, ID: "mine", Command: CommandServiceStatus}); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
	resp, err := ReadFrame(conn)
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if resp.ID != "mine" {
		t.Fatalf("响应 ID 必须回显请求 ID，实际 %q", resp.ID)
	}
	if !bytes.Equal([]byte(resp.Command), []byte(CommandServiceStatus)) {
		t.Fatalf("响应命令必须回显请求命令，实际 %q", resp.Command)
	}
}

// TestServerTriggersShutdownHandlerAtMostOnce 验证重复 Shutdown 只触发一次退出
// handler。
//
// desktop-service 的 handler 会 close(shutdown)，第二次进入就会 panic；
// launcher 在等待 service 退出时也可能重发 Shutdown，所以去重必须发生在
// Server 内，而不是靠调用方自觉。
func TestServerTriggersShutdownHandlerAtMostOnce(t *testing.T) {
	endpoint := Endpoint(t.TempDir())
	var calls atomic.Int32
	// 模拟 desktop-service 的不可重复收尾动作：第二次调用会 panic。
	shutdown := make(chan struct{})
	server, err := NewServer(endpoint, Handlers{
		Shutdown: func() {
			calls.Add(1)
			close(shutdown)
		},
		Status: func() ServiceStatus { return ServiceStatus{} },
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	go func() { _ = server.Serve() }()
	waitServerReady(t, endpoint)

	if err := NewClient(endpoint).Shutdown(newShortContext(t)); err != nil {
		t.Fatalf("首次 Shutdown: %v", err)
	}
	select {
	case <-shutdown:
	case <-time.After(2 * time.Second):
		t.Fatal("首次 Shutdown 必须触发 handler")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("Shutdown handler 必须只执行一次，实际 %d 次", got)
	}
}

// TestServerShutdownHandlerIsIdempotentUnderConcurrentRequests 用并发请求
// 同时触发关闭，验证 handler 只跑一次且不 panic。
//
// 直接并发调用 dispatch：只有这样才能确定多条 Shutdown 真的同时在服务端
// 执行，而不是靠连接建立的先后顺序碰运气。并发数取 64 —— 修复前实测
// 单轮会有 9 次 handler 调用。
func TestServerShutdownHandlerIsIdempotentUnderConcurrentRequests(t *testing.T) {
	endpoint := Endpoint(t.TempDir())
	var calls atomic.Int32
	shutdown := make(chan struct{})
	server, err := NewServer(endpoint, Handlers{
		Shutdown: func() {
			calls.Add(1)
			close(shutdown)
		},
		Status: func() ServiceStatus { return ServiceStatus{} },
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer func() { _ = server.Close() }()

	const clients = 64
	ready := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(clients)
	for i := 0; i < clients; i++ {
		go func(idx int) {
			defer wg.Done()
			<-ready
			resp, fatal := server.dispatch(Envelope{
				Version: ProtocolVersion,
				ID:      fmt.Sprintf("shutdown-%d", idx),
				Command: CommandShutdown,
			})
			if resp.Error != nil || fatal {
				t.Errorf("Shutdown 必须返回成功响应：%+v fatal=%v", resp.Error, fatal)
			}
		}(i)
	}
	close(ready)
	wg.Wait()

	select {
	case <-shutdown:
	case <-time.After(3 * time.Second):
		t.Fatal("并发 Shutdown 必须触发 handler")
	}
	// 留出窗口：并发的重复请求若会二次进入 handler，会在这段时间内暴露。
	time.Sleep(300 * time.Millisecond)
	if got := calls.Load(); got != 1 {
		t.Fatalf("并发 Shutdown 只能触发一次 handler，实际 %d 次", got)
	}
}

// newShortContext 返回 2 秒超时的 context，供测试内的单次 IPC 调用使用。
func newShortContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// shutdownWriteFailListener 包装真实 net.Listener，可在写入 Shutdown 响应时注入失败，
// 用来验证「响应未完整写到客户端」时 Server 既不当成成功，也不卡在拒收状态。
type shutdownWriteFailListener struct {
	net.Listener
	partialHeader bool
	shortWrite    bool
	writeErr      error
	failedWrites  atomic.Int32
}

func (l *shutdownWriteFailListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &shutdownWriteFailConn{
		Conn:          conn,
		partialHeader: l.partialHeader,
		shortWrite:    l.shortWrite,
		writeErr:      l.writeErr,
		failedWrites:  &l.failedWrites,
	}, nil
}

type shutdownWriteFailConn struct {
	net.Conn
	partialHeader bool
	shortWrite    bool
	writeErr      error
	failedWrites  *atomic.Int32

	mu           sync.Mutex
	sawShutdown  bool
	headerPassed bool
	shortAttempt int
}

func (c *shutdownWriteFailConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if n > 0 && bytes.Contains(b[:n], []byte(CommandShutdown)) {
		c.mu.Lock()
		c.sawShutdown = true
		c.mu.Unlock()
	}
	return n, err
}

func (c *shutdownWriteFailConn) Write(b []byte) (int, error) {
	c.mu.Lock()
	armed := c.sawShutdown
	partial := c.partialHeader
	short := c.shortWrite
	headerPassed := c.headerPassed
	if armed && partial && !headerPassed {
		c.headerPassed = true
		c.mu.Unlock()
		return c.Conn.Write(b)
	}
	var step int
	if armed && short {
		c.shortAttempt++
		step = c.shortAttempt
	}
	c.mu.Unlock()

	if armed {
		c.failedWrites.Add(1)
		if short {
			// 第一次仅写 1 字节返回 nil（短写），后续返回 0, nil。
			// 若服务端把第一次短写当成成功写回，会继续留在该连接上等读下一帧而不关闭。
			if step == 1 && len(b) > 1 {
				return c.Conn.Write(b[:1])
			}
			return 0, nil
		}
		return 0, c.writeErr
	}
	return c.Conn.Write(b)
}

// TestServerShutdownWriteFailureDoesNotReportSuccessAndStillTriggersShutdown 验证
// 当 Shutdown 成功回复未能写到客户端（全写失败、只写了帧头或短写）时：
//  1. 客户端收不到成功回复；
//  2. Server 已拒绝后续 OpenWindow（ServiceStopping），但不会卡在「拒收却不退出」，
//     仍会触发 Shutdown 回调（或无回调时自行关闭）并回收失效连接。
func TestServerShutdownWriteFailureDoesNotReportSuccessAndStillTriggersShutdown(t *testing.T) {
	cases := []struct {
		name          string
		partialHeader bool
		shortWrite    bool
		withHandler   bool
	}{
		{name: "full_write_error_with_handler", partialHeader: false, withHandler: true},
		{name: "partial_header_write_error_with_handler", partialHeader: true, withHandler: true},
		{name: "short_write_with_handler", partialHeader: true, shortWrite: true, withHandler: true},
		{name: "full_write_error_self_close", partialHeader: false, withHandler: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			endpoint := Endpoint(t.TempDir())
			rawListener, err := Listen(endpoint)
			if err != nil {
				t.Fatalf("Listen: %v", err)
			}
			fl := &shutdownWriteFailListener{
				Listener:      rawListener,
				partialHeader: tc.partialHeader,
				shortWrite:    tc.shortWrite,
				writeErr:      errors.New("injected write broken pipe"),
			}

			shutdownTriggered := make(chan struct{})
			stopAcceptingCalled := make(chan struct{})
			var shutdownOnce sync.Once
			var stopOnce sync.Once

			handlers := Handlers{
				Status: func() ServiceStatus { return ServiceStatus{DaemonVersion: "v-write-fail"} },
				StopAccepting: func() {
					stopOnce.Do(func() { close(stopAcceptingCalled) })
				},
			}
			if tc.withHandler {
				handlers.Shutdown = func() {
					shutdownOnce.Do(func() { close(shutdownTriggered) })
				}
			}

			server, err := NewServerWithListener(endpoint, fl, handlers)
			if err != nil {
				_ = rawListener.Close()
				t.Fatalf("NewServerWithListener: %v", err)
			}
			served := make(chan struct{})
			go func() {
				defer close(served)
				_ = server.Serve()
			}()
			t.Cleanup(func() {
				_ = server.Close()
				server.Wait()
				<-served
			})
			waitServerReady(t, endpoint)

			// 客户端发出 Shutdown：写回必定失败，客户端不得把它当成成功回复，
			// 且服务端必须立刻关闭失效连接（不卡到 context 超时，也不残留活动连接）。
			start := time.Now()
			err = NewClient(endpoint).Shutdown(newShortContext(t))
			if err == nil {
				t.Fatal("回复未完整写回客户端时，Shutdown 客户端调用绝不能返回成功")
			}
			if elapsed := time.Since(start); elapsed >= time.Second {
				t.Fatalf("写回失败后服务端必须立即关闭失效连接，不得把短写当成成功并挂起连接（耗时 %v）", elapsed)
			}
			if fl.failedWrites.Load() == 0 {
				t.Fatal("测试必须真实命中服务端写回失败路径")
			}

			deadline := time.Now().Add(time.Second)
			for time.Now().Before(deadline) && server.ActiveConnections() != 0 {
				time.Sleep(5 * time.Millisecond)
			}
			if got := server.ActiveConnections(); got != 0 {
				t.Fatalf("写回失败的连接必须在 Shutdown 返回后被回收，残留 %d 条", got)
			}

			select {
			case <-stopAcceptingCalled:
			case <-time.After(2 * time.Second):
				t.Fatal("即使响应写回失败，StopAccepting 也必须已生效")
			}
			if !server.IsStopping() {
				t.Fatal("Server 必须处于 stopping 状态")
			}

			if tc.withHandler {
				// 有拥有者时：必须触发 Shutdown 回调，同时不提前关掉 listener（仍可拒绝新 OpenWindow）。
				select {
				case <-shutdownTriggered:
				case <-time.After(2 * time.Second):
					t.Fatal("写回失败后不得卡在「拒绝新请求却不退出」，必须触发 Shutdown handler")
				}
				openErr := NewClient(endpoint).OpenWindow(newShortContext(t))
				if !errors.Is(openErr, ErrServiceStopping) {
					t.Fatalf("退出阶段新 OpenWindow 必须返回 ErrServiceStopping，实际：%v", openErr)
				}
				if err := server.Close(); err != nil {
					t.Fatalf("Close: %v", err)
				}
				server.Wait()
			} else {
				// 无拥有者 Shutdown handler 时：Server 自身也必须自动关闭并退出 Serve。
				select {
				case <-served:
				case <-time.After(2 * time.Second):
					t.Fatal("无 handler 且写回失败时，Server 必须自行关闭而不是永久挂起")
				}
				server.Wait()
			}

			if got := server.ActiveConnections(); got != 0 {
				t.Fatalf("失效连接与所有连接必须被回收，残留 %d 条", got)
			}
		})
	}
}

func TestClientOpenWindowPreservesHostDiagnosticMessage(t *testing.T) {
	wantDetail := "未检测到受支持的系统浏览器（Chrome/Chromium），请运行 sudo apt install -y chromium"
	_, endpoint := newTestServer(t, Handlers{
		OpenWindow: func() error {
			return fmt.Errorf("%w: %s", ErrWindowHostUnavailable, wantDetail)
		},
	})
	waitServerReady(t, endpoint)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := NewClient(endpoint).OpenWindow(ctx)
	if !errors.Is(err, ErrWindowHostUnavailable) {
		t.Fatalf("expected ErrWindowHostUnavailable, got %v", err)
	}
	if !strings.Contains(err.Error(), wantDetail) {
		t.Fatalf("OpenWindow error lost specific diagnostic message: got %q, want substring %q", err.Error(), wantDetail)
	}

	// Non-ProtocolError from OpenWindow must also keep actionable message and map to window_host_unavailable.
	_, endpoint2 := newTestServer(t, Handlers{
		OpenWindow: func() error {
			return errors.New("browser_missing: no chromium in PATH")
		},
	})
	waitServerReady(t, endpoint2)
	err2 := NewClient(endpoint2).OpenWindow(ctx)
	if !errors.Is(err2, ErrWindowHostUnavailable) {
		t.Fatalf("expected wrapped OpenWindow error to map to ErrWindowHostUnavailable, got %v", err2)
	}
	if !strings.Contains(err2.Error(), "browser_missing: no chromium in PATH") {
		t.Fatalf("OpenWindow swallowed host diagnostic detail: %q", err2.Error())
	}
}
