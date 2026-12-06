package desktop

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

// serveOnceInBackground 在后台接受恰好一条连接并立即关闭服务端句柄，
// 返回的通道在后台 Accept 返回后关闭。
//
// Windows 命名管道的第一个实例处于未连接状态，客户端必须等 Accept 调用
// ConnectNamedPipe 才能连上；不 Accept 时 Dial 会一直忙等直到超时。
// 接受后必须立刻关闭服务端连接：只要还有一个实例句柄存活，
// 同名管道的下一次 ListenPipe（FILE_CREATE）就会失败。
//
// 只接受一条而不是循环接受：循环会在 Close 之后再次向 winio 的 acceptCh 发送，
// 而 listenerRoutine 此时已退出，该发送永久阻塞。
func serveOnceInBackground(t *testing.T, listener net.Listener) <-chan struct{} {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		_ = conn.Close()
	}()
	return done
}

func TestEndpointIsStableForSameStateDirAndDistinctForAnother(t *testing.T) {
	stateA := t.TempDir()
	stateB := t.TempDir()

	first := Endpoint(stateA)
	if first == "" {
		t.Fatal("Endpoint 不得为空")
	}
	if again := Endpoint(stateA); again != first {
		t.Fatalf("同一 state directory 的 endpoint 必须稳定：%q vs %q", first, again)
	}
	if Endpoint(stateB) == first {
		t.Fatal("不同 state directory 必须得到不同 endpoint")
	}
}

func TestDialReportsServiceUnavailableWhenNothingListens(t *testing.T) {
	endpoint := Endpoint(t.TempDir())

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	conn, err := Dial(ctx, endpoint)
	if conn != nil {
		_ = conn.Close()
		t.Fatal("没有 service 时不得返回连接")
	}
	if !errors.Is(err, ErrServiceUnavailable) {
		t.Fatalf("无 service 必须返回 ErrServiceUnavailable，实际：%v", err)
	}
	if ProtocolErrorCode(err) != CodeServiceUnavailable {
		t.Fatalf("连接错误码必须是 %s，实际：%s", CodeServiceUnavailable, ProtocolErrorCode(err))
	}
}

func TestDialReportsUnavailableAfterListenerClosed(t *testing.T) {
	endpoint := Endpoint(t.TempDir())

	listener, err := Listen(endpoint)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	if err := listener.Close(); err != nil {
		t.Fatalf("Close listener: %v", err)
	}

	// 关闭后端点残留（socket 文件 / 管道名），但已无人监听：必须判定为「无 service」，
	// 否则 launcher 会误以为服务还在而不启动新实例，或反过来误启动第二个实例。
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := Dial(ctx, endpoint); !errors.Is(err, ErrServiceUnavailable) {
		t.Fatalf("listener 关闭后必须返回 ErrServiceUnavailable，实际：%v", err)
	}
}

func TestListenRefusesToTakeOverALiveEndpoint(t *testing.T) {
	endpoint := Endpoint(t.TempDir())

	listener, err := Listen(endpoint)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer func() { _ = listener.Close() }()

	if _, err := Listen(endpoint); err == nil {
		t.Fatal("已有存活 listener 时 Listen 必须失败，不得悄悄接管端点")
	}
}

func TestListenRejectsEmptyEndpoint(t *testing.T) {
	if _, err := Listen(""); err == nil {
		t.Fatal("空 endpoint 必须报错")
	}
	if _, err := Dial(context.Background(), ""); err == nil {
		t.Fatal("空 endpoint 的 Dial 必须报错")
	}
}

func TestListenAndDialRepeatWithoutLeakingEndpoints(t *testing.T) {
	endpoint := Endpoint(t.TempDir())
	for i := 0; i < 5; i++ {
		listener, err := Listen(endpoint)
		if err != nil {
			t.Fatalf("第 %d 次 Listen: %v", i, err)
		}
		served := serveOnceInBackground(t, listener)

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		conn, err := Dial(ctx, endpoint)
		cancel()
		if err != nil {
			_ = listener.Close()
			<-served
			t.Fatalf("第 %d 次 Dial: %v", i, err)
		}
		// 顺序很关键：必须先等服务端 Accept 返回，再关闭客户端连接。
		// 若客户端先断开，go-winio 的 connectPipe 会得到 ERROR_NO_DATA 并自动
		// 创建下一个实例继续等待，Accept 永不返回，测试与 Close 互相卡死。
		<-served
		_ = conn.Close()
		if err := listener.Close(); err != nil {
			t.Fatalf("第 %d 次 Close: %v", i, err)
		}
	}
}
