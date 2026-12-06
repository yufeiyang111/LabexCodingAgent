package desktop

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

// Client 是本机 IPC 客户端，供 launcher 与托盘等短命调用方使用。
//
// 每次调用建立一条连接、发一帧、读一帧、关闭连接：IPC 只有三个无状态命令，
// 不需要复用长连接。
type Client struct {
	endpoint string
}

// NewClient 构造指向 endpoint 的客户端。连接在具体调用时才建立。
func NewClient(endpoint string) *Client { return &Client{endpoint: endpoint} }

// Endpoint 返回客户端的目标端点。
func (c *Client) Endpoint() string { return c.endpoint }

// OpenWindow 请求 service 打开或激活窗口。
//
// G1 没有 host 时返回带 window_host_unavailable 错误码的稳定错误；
// 调用方不得把它当成成功，也不得回退到系统浏览器。
func (c *Client) OpenWindow(ctx context.Context) error {
	_, err := c.call(ctx, CommandOpenWindow)
	return err
}

// Shutdown 请求 service 优雅退出。
func (c *Client) Shutdown(ctx context.Context) error {
	_, err := c.call(ctx, CommandShutdown)
	return err
}

// ServiceStatus 查询 service 的脱敏状态。
func (c *Client) ServiceStatus(ctx context.Context) (ServiceStatus, error) {
	resp, err := c.call(ctx, CommandServiceStatus)
	if err != nil {
		return ServiceStatus{}, err
	}
	var status ServiceStatus
	if len(resp.Payload) == 0 {
		return ServiceStatus{}, &ProtocolError{Code: CodeProtocolError, Message: "service_status 响应缺少载荷"}
	}
	if err := json.Unmarshal(resp.Payload, &status); err != nil {
		return ServiceStatus{}, &ProtocolError{Code: CodeProtocolError, Message: "service_status 响应载荷无法解析"}
	}
	return status, nil
}

func (c *Client) call(ctx context.Context, cmd Command) (Envelope, error) {
	conn, err := Dial(ctx, c.endpoint)
	if err != nil {
		return Envelope{}, err
	}
	defer func() { _ = conn.Close() }()

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}

	id, err := newRequestID()
	if err != nil {
		return Envelope{}, &ProtocolError{Code: CodeInternalError, Message: "无法生成 IPC 请求 ID"}
	}
	req := Envelope{Version: ProtocolVersion, ID: id, Command: cmd}
	if err := WriteFrame(conn, req); err != nil {
		return Envelope{}, fmt.Errorf("%w：发送 %s 请求失败：%v", ErrServiceNotResponding, cmd, err)
	}
	resp, err := ReadFrame(conn)
	if err != nil {
		return Envelope{}, fmt.Errorf("%w：读取 %s 响应失败：%v", ErrServiceNotResponding, cmd, err)
	}
	if resp.Version != ProtocolVersion {
		return Envelope{}, ErrVersionMismatch
	}
	if resp.ID != id {
		return Envelope{}, &ProtocolError{Code: CodeProtocolError, Message: "IPC 响应请求 ID 不匹配"}
	}
	if resp.Command != cmd {
		return Envelope{}, &ProtocolError{Code: CodeProtocolError, Message: "IPC 响应命令不匹配"}
	}
	if resp.Error != nil {
		return resp, resp.Error
	}
	return resp, nil
}

func newRequestID() (string, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}
