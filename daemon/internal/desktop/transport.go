package desktop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"path/filepath"
	"runtime"
	"strings"
)

// 连接阶段的三个可区分失败。launcher 必须区分它们：
// 「无 service」才允许启动新的 desktop-service；「被拒绝」与「未响应」表示
// 端点上已经有东西，绝不能再起第二个实例。
var (
	ErrServiceUnavailable   = &ProtocolError{Code: CodeServiceUnavailable, Message: "本机没有正在运行的 desktop-service"}
	ErrServiceAccessDenied  = &ProtocolError{Code: CodeServiceAccessDenied, Message: "本机 IPC 端点拒绝当前用户访问"}
	ErrServiceNotResponding = &ProtocolError{Code: CodeServiceNotResponding, Message: "本机 IPC 端点存在但未响应"}
)

// Endpoint 返回 state directory 对应的本机 IPC 端点（Windows 为命名管道路径，
// Linux 为 Unix domain socket 路径）。同一 state directory 的结果稳定；
// 不同 state directory 得到不同端点，两个 state directory 的 service 不会互相顶替。
func Endpoint(stateDir string) string {
	canonical := filepath.Clean(strings.TrimSpace(stateDir))
	if runtime.GOOS == "windows" {
		canonical = strings.ToLower(canonical)
	}
	sum := sha256.Sum256([]byte(canonical))
	return platformEndpoint(canonical, hex.EncodeToString(sum[:])[:16])
}

// Dial 连接本机 IPC 端点。失败原因通过上面三个哨兵错误区分。
func Dial(ctx context.Context, endpoint string) (net.Conn, error) {
	if endpoint == "" {
		return nil, &ProtocolError{Code: CodeConnectFailed, Message: "IPC 端点为空"}
	}
	return platformDial(ctx, endpoint)
}

// Listen 在本机 IPC 端点上监听。端点已被存活 service 占用时必须失败，
// 不得接管；仅在确认无人监听（崩溃残留）时才回收。
func Listen(endpoint string) (net.Listener, error) {
	if endpoint == "" {
		return nil, &ProtocolError{Code: CodeConnectFailed, Message: "IPC 端点为空"}
	}
	return platformListen(endpoint)
}

func endpointNotResponding(err error) error {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return ErrServiceNotResponding
	}
	return nil
}
