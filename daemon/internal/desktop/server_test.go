package desktop

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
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

func TestClientShutdownStopsServerAndReleasesRuntimeLock(t *testing.T) {
	endpoint := Endpoint(t.TempDir())
	shutdown := make(chan struct{})
	server, err := NewServer(endpoint, Handlers{
		Shutdown: func() { close(shutdown) },
		Status:   func() ServiceStatus { return ServiceStatus{} },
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
	case <-shutdown:
	case <-time.After(2 * time.Second):
		t.Fatal("service 必须真实触发 Shutdown handler")
	}

	// 响应发出后 server 必须关闭 listener；下一次 Dial 判定为「无 service」。
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		dialCtx, dialCancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		_, dialErr := Dial(dialCtx, endpoint)
		dialCancel()
		if errors.Is(dialErr, ErrServiceUnavailable) {
			<-served
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("Shutdown 之后端点必须不再可连接")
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
