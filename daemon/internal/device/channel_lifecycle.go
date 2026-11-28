package device

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/gorilla/websocket"
)

// watchContext 在 Run 期间监听外部 ctx 取消：一旦触发即调用 Stop 关闭活动连接，
// 解除 ReadMessage 阻塞。返回收尾函数用于等待监听协程退出，避免 goroutine 泄漏。
func (c *Channel) watchContext(ctx context.Context) func() {
	watchStop := make(chan struct{})
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		select {
		case <-ctx.Done():
			c.Stop()
		case <-c.stopCh:
		case <-watchStop:
		}
	}()
	return func() {
		close(watchStop)
		<-watchDone
	}
}

// dialConn 建立 WebSocket 连接；无论外部 ctx 取消还是 Stop()，都会立刻中止在途拨号。
func (c *Channel) dialConn(ctx context.Context, url string) (*websocket.Conn, error) {
	dialer := websocket.Dialer{
		HandshakeTimeout: c.config.HandshakeTimeout,
		// 不做 Origin 校验：daemon 不是浏览器，服务端也不校验它
		// （凭据在 auth.hello 里交换）。
	}
	dialCtx, cancelDial := context.WithCancel(ctx)
	dialWatchDone := make(chan struct{})
	go func() {
		defer close(dialWatchDone)
		select {
		case <-c.stopCh:
			cancelDial()
		case <-dialCtx.Done():
		}
	}()
	conn, response, err := dialer.DialContext(dialCtx, url, http.Header{})
	cancelDial()
	<-dialWatchDone
	if err != nil {
		if response != nil {
			return nil, fmt.Errorf("ws dial %s: http %d", url, response.StatusCode)
		}
		return nil, fmt.Errorf("ws dial %s: %w", url, err)
	}
	return conn, nil
}

// installConn 在同一把互斥锁下校验“未停止且 ctx 未取消”并安装 c.conn，
// 防止 Dial 成功与 Stop()/cancel 之间发生“先看到 conn==nil 后又安装活连接”的竞态。
func (c *Channel) installConn(ctx context.Context, conn *websocket.Conn) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped || ctx.Err() != nil {
		return errors.New("channel stopped before conn install")
	}
	c.conn = conn
	c.sessionTicket = ""
	c.pendingCounts = 0
	c.pendingWorkspaceIDs = nil
	return nil
}

func closeWebSocketConn(conn *websocket.Conn) {
	if conn == nil {
		return
	}
	_ = conn.WriteControl(websocket.CloseMessage,
		websocket.FormatCloseMessage(websocket.CloseNormalClosure, "client stopping"),
		time.Now().Add(time.Second))
	_ = conn.Close()
}
