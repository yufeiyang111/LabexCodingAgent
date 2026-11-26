package device

import (
	"errors"
	"math/rand"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

// 关闭码（与后端 DeviceRevokedCloseStatus 逐条对应）。
//
// 这四个值的含义在两端各写一次是必要的——它们是线上契约，不是实现细节。
const (
	// CloseDeviceRevoked 设备被吊销：清凭据，不重连。
	CloseDeviceRevoked = 4401
	// ClosePendingConfirm 设备未确认：提示用户去网页确认，退避后可重试。
	ClosePendingConfirm = 4403
	// CloseSuperseded 同一设备建了新连接：退避重连。
	CloseSuperseded = 4409
	// CloseProtocolOutOfRange 协议不兼容：提示升级，不重连。
	CloseProtocolOutOfRange = 4426
)

// 连接状态（OnStateChange 的 state 参数取值）。
const (
	StateConnected = "connected"
	StateRetry     = "retry"
	StateRevoked   = "revoked"
	StateProtocol  = "protocol"
	StatePending   = "pending"
)

// 不可恢复的握手失败原因。
var (
	// ErrDeviceRevoked 设备被吊销：必须清除本地凭据。
	ErrDeviceRevoked = errors.New("device revoked")
	// ErrProtocolOutOfRange 协议不兼容：必须升级 daemon。
	ErrProtocolOutOfRange = errors.New("protocol out of range")
	// ErrPendingConfirm 设备尚未在网页确认。
	ErrPendingConfirm = errors.New("device pending confirm")
)

// classifyClose 把 gorilla 的关闭错误翻成可判定的原因。
//
// 这一步是"吊销不重连"的落点：服务端用 4401 关闭连接时，
// 如果我们只是当成普通断线，daemon 会无限重连一台已被吊销的设备。
func classifyClose(err error) error {
	var closeErr *websocket.CloseError
	if errors.As(err, &closeErr) {
		switch closeErr.Code {
		case CloseDeviceRevoked:
			return &classifyError{kind: ErrDeviceRevoked, detail: closeErr.Text}
		case CloseProtocolOutOfRange:
			return &classifyError{kind: ErrProtocolOutOfRange, detail: closeErr.Text}
		case ClosePendingConfirm:
			return &classifyError{kind: ErrPendingConfirm, detail: closeErr.Text}
		case CloseSuperseded:
			// 同一设备开了第二个连接。退避重连即可（通常是本地启动了两个实例）。
			return &classifyError{kind: nil, detail: "connection superseded: " + closeErr.Text}
		default:
			return &classifyError{kind: nil,
				detail: "ws closed " + itoa(closeErr.Code) + ": " + closeErr.Text}
		}
	}
	return err
}

// classifyError 保留"属于哪一类"与"服务端说了什么"两件事。
//
// 直接用 fmt.Errorf("%w: %s") 会把 detail 拼进 message，导致 Is 判定正确
// 但日志里重复出现两次类别名。这里让 Error() 只输出 detail，
// 需要分类时用 Is。
type classifyError struct {
	kind   error
	detail string
}

func (e *classifyError) Error() string { return e.detail }

func (e *classifyError) Is(target error) bool { return target == e.kind }

func itoa(value int) string {
	// 避免为一个日志字段引入 strconv。
	if value == 0 {
		return "0"
	}
	digits := make([]byte, 0, 8)
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}

// errorForAuthCode 把 auth.error 的 code 翻成对应的哨兵错误。
func errorForAuthCode(code, message string) error {
	switch code {
	case "DEVICE_REVOKED":
		return &classifyError{kind: ErrDeviceRevoked, detail: message}
	case "PROTOCOL_OUT_OF_RANGE":
		return &classifyError{kind: ErrProtocolOutOfRange, detail: message}
	case "DEVICE_PENDING_CONFIRM":
		return &classifyError{kind: ErrPendingConfirm, detail: message}
	default:
		return &classifyError{detail: "auth failed (" + code + "): " + message}
	}
}

// nextBackoff 指数增长并加抖动。
//
// 抖动是必要的：用户可能同时开多台机器，服务端重启后如果没有抖动，
// 所有 daemon 会在同一毫秒重连。
func nextBackoff(current, maximum time.Duration) time.Duration {
	next := current * 2
	if next > maximum {
		next = maximum
	}
	jitter := time.Duration(rand.Int63n(int64(next/4 + 1)))
	return next + jitter
}

// websocketURL 把 http(s) 根地址换成 ws(s)，并拼上 /api/ws/device。
//
// 走 /api 前缀是因为生产由 Caddy 按 /api/* 反代到后端；
// 与 REST 共用同一个入口也省掉一条额外的代理规则。
func websocketURL(serverURL string) string {
	base := strings.TrimRight(strings.TrimSpace(serverURL), "/")
	switch {
	case strings.HasPrefix(base, "https://"):
		base = "wss://" + strings.TrimPrefix(base, "https://")
	case strings.HasPrefix(base, "http://"):
		base = "ws://" + strings.TrimPrefix(base, "http://")
	}
	return base + "/api/ws/device"
}
