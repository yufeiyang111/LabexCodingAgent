// Package desktop 是 launcher ↔ desktop-service 的本机控制平面。
//
// G1 只交付 IPC 骨架：版本化、长度前缀的 JSON 协议，以及 Windows 命名管道 /
// Linux Unix domain socket 上的客户端与服务端。它不创建窗口 host、不承载
// WSS、HTTP UI 或 StateHub；这些归属后续阶段。
//
// 协议刻意只有三个命令，且请求帧不携带任何业务参数：token、URL、命令、
// 路径都不能通过 IPC 传递，状态刷新与同步动作属于 loopback HTTP 通道。
package desktop

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
)

// ProtocolVersion 是本机 IPC 协议的版本号。版本不一致时服务端返回
// version_mismatch，launcher 必须报错退出而不是启动第二个 service。
const ProtocolVersion = 1

// frameHeaderBytes 是帧头长度：4 字节大端无符号长度前缀。
const frameHeaderBytes = 4

const (
	// MaxFrameBytes 是单个 JSON 帧的上限。三个命令的请求与响应都远小于此值；
	// 上限的作用是让恶意或损坏的对端无法用巨大长度前缀迫使本进程预分配内存。
	MaxFrameBytes = 16 * 1024
	// MaxRequestIDBytes 是请求 ID 的长度上限。
	MaxRequestIDBytes = 64
)

// Command 是 IPC 支持的全部命令枚举。除这三个之外一律返回 unknown_command。
type Command string

const (
	// CommandOpenWindow 请求 service 打开或激活 UI 窗口。
	CommandOpenWindow Command = "open_window"
	// CommandShutdown 请求 service 优雅退出。
	CommandShutdown Command = "shutdown"
	// CommandServiceStatus 查询 service 的脱敏状态。
	CommandServiceStatus Command = "service_status"
)

// ErrorCode 是稳定的机器可读错误码，launcher 与后续阶段按它分支，不解析消息文本。
type ErrorCode string

const (
	CodeBadFrame              ErrorCode = "bad_frame"
	CodeFrameTooLarge         ErrorCode = "frame_too_large"
	CodeVersionMismatch       ErrorCode = "version_mismatch"
	CodeInvalidRequestID      ErrorCode = "invalid_request_id"
	CodeUnknownCommand        ErrorCode = "unknown_command"
	CodeUnexpectedPayload     ErrorCode = "unexpected_payload"
	CodeWindowHostUnavailable ErrorCode = "window_host_unavailable"
	CodeServiceStopping       ErrorCode = "service_stopping"
	CodeProtocolError         ErrorCode = "protocol_error"
	// 连接阶段的三个结果必须各有独立错误码：launcher 只在 service_unavailable 时
	// 才允许启动新的 desktop-service，access_denied 与 not_responding 表示端点上
	// 已经有东西，再起一个实例会造成两个 service 并存。
	CodeServiceUnavailable   ErrorCode = "service_unavailable"
	CodeServiceAccessDenied  ErrorCode = "service_access_denied"
	CodeServiceNotResponding ErrorCode = "service_not_responding"
	CodeConnectFailed        ErrorCode = "connect_failed"
	CodeInternalError        ErrorCode = "internal_error"
)

// ProtocolError 是带稳定错误码的协议层错误。
type ProtocolError struct {
	Code    ErrorCode `json:"code"`
	Message string    `json:"message"`
}

func (e *ProtocolError) Error() string {
	if e == nil {
		return ""
	}
	return string(e.Code) + ": " + e.Message
}

// Is 让同一错误码的协议错误互相等价：跨 IPC 边界传输后错误是重新构造的
// *ProtocolError，指针不再相同，调用方仍能用 errors.Is(err, ErrXxx) 判定。
func (e *ProtocolError) Is(target error) bool {
	other, ok := target.(*ProtocolError)
	return ok && e != nil && other != nil && e.Code == other.Code
}

// 协议层哨兵错误，供调用方 errors.Is 判定；它们同时是 *ProtocolError。
var (
	ErrBadFrame              = &ProtocolError{Code: CodeBadFrame, Message: "IPC 帧格式非法"}
	ErrFrameTooLarge         = &ProtocolError{Code: CodeFrameTooLarge, Message: "IPC 帧超过大小上限"}
	ErrVersionMismatch       = &ProtocolError{Code: CodeVersionMismatch, Message: "IPC 协议版本不兼容，请升级 labex-daemon"}
	ErrInvalidRequestID      = &ProtocolError{Code: CodeInvalidRequestID, Message: "IPC 请求 ID 非法"}
	ErrUnknownCommand        = &ProtocolError{Code: CodeUnknownCommand, Message: "IPC 命令不受支持"}
	ErrUnexpectedPayload     = &ProtocolError{Code: CodeUnexpectedPayload, Message: "IPC 请求不得携带任何参数"}
	ErrWindowHostUnavailable = &ProtocolError{Code: CodeWindowHostUnavailable, Message: "窗口宿主不可用：当前 daemon 版本尚未实现桌面窗口 host（G1 仅提供 IPC 骨架）"}
	ErrServiceStopping       = &ProtocolError{Code: CodeServiceStopping, Message: "desktop-service 正在退出，不再接受新请求"}
	ErrPeerClosed            = &ProtocolError{Code: CodeProtocolError, Message: "IPC 对端已关闭连接"}
)

// ProtocolErrorCode 取出错误链上最内层的稳定错误码。
func ProtocolErrorCode(err error) ErrorCode {
	var protocolErr *ProtocolError
	if errors.As(err, &protocolErr) {
		return protocolErr.Code
	}
	return ""
}

// Envelope 是 IPC 帧的 JSON 载荷。请求帧的 Payload 必须为空（见 ValidateRequest）；
// 响应帧用 Payload 承载 ServiceStatus，或用 Error 承载稳定错误。
type Envelope struct {
	Version int             `json:"v"`
	ID      string          `json:"id"`
	Command Command         `json:"cmd"`
	Payload json.RawMessage `json:"payload,omitempty"`
	Error   *ProtocolError  `json:"error,omitempty"`
}

// ServiceStatus 是 service_status 响应的载荷：只含脱敏运行状态，不含凭据、
// 会话票据、路径或任何业务参数。
type ServiceStatus struct {
	DaemonVersion       string `json:"daemon_version"`
	WindowHostAvailable bool   `json:"window_host_available"`
	// PID 是 service 进程的 OS 进程 ID。
	//
	// launcher 用它确认端口上的 service 就是自己刚启动的子进程：两个 launcher
	// 可能同时判定「没有 service」并各自启动一个，只有一个能取得 runtime 锁，
	// 另一个必须靠 PID 认出响应者不是自己的子进程，从而不得关闭它。
	PID int `json:"pid"`
	// Paired 表示本机是否已持有设备凭据。
	Paired bool `json:"paired"`
	// PairedKnown 表示 Paired 是否是已确认的事实。
	//
	// false 表示「暂时无法确认」：service 启动时第一次读凭据就失败，
	// 或之前从未成功读过凭据库。此时 Paired=false 不代表未配对，
	// 调用方不能用它推断「需要重新配对」。
	PairedKnown bool `json:"paired_known"`
	// CredentialRefreshFailed 表示最近一次凭据刷新失败，但已有已知配对状态。
	CredentialRefreshFailed bool `json:"credential_refresh_failed,omitempty"`
	// ConnectionState 是权威连接态投影，取值与托盘投影一致：
	// unpaired / connecting / connected / retry / pending / revoked / protocol / error。
	ConnectionState string `json:"connection_state"`
	// ErrorCode 是可恢复错误的稳定机器码，正常时为空。
	ErrorCode string `json:"error_code,omitempty"`
	// ErrorMessage 是给用户看的一句话说明，不含凭据、票据、路径或内部细节。
	ErrorMessage string `json:"error_message,omitempty"`
}

// 运行态错误码。它们只描述「service 当前处于哪种可恢复错误」，
// 不携带任何凭据内容或内部路径。
const (
	// StatusErrorCredentialStore 表示系统凭据库不可用（不是未配对）。
	StatusErrorCredentialStore = "credential_store_unavailable"
	// StatusErrorConfig 表示配置文件无法读取或解析。
	StatusErrorConfig = "config_invalid"
	// StatusErrorBindingConflict 表示绑定配置自相矛盾（如同一目录被两个项目占用）。
	StatusErrorBindingConflict = "binding_conflict"
	// StatusErrorDirectoryLock 表示某个绑定目录已被另一个 daemon 占用。
	StatusErrorDirectoryLock = "directory_locked"
	// StatusErrorChannel 表示设备通道初始化失败。
	StatusErrorChannel = "channel_init_failed"
	// StatusErrorRevoked 表示设备已被服务端吊销，需要重新配对。
	StatusErrorRevoked = "device_revoked"
	// StatusErrorProtocol 表示协议版本不兼容，需要升级 daemon。
	StatusErrorProtocol = "protocol_incompatible"
)

// WriteFrame 把一个信封按「4 字节大端长度前缀 + JSON」写出。
func WriteFrame(w io.Writer, env Envelope) error {
	payload, err := json.Marshal(env)
	if err != nil {
		return fmt.Errorf("编码 IPC 帧失败：%w", err)
	}
	if len(payload) > MaxFrameBytes {
		return ErrFrameTooLarge
	}
	var header [frameHeaderBytes]byte
	binary.BigEndian.PutUint32(header[:], uint32(len(payload)))
	if err := writeFull(w, header[:]); err != nil {
		return err
	}
	return writeFull(w, payload)
}

func writeFull(w io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := w.Write(data)
		if n > 0 {
			data = data[n:]
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
	}
	return nil
}

// ReadFrame 读入一个完整帧。
//
// 帧头声明的长度超过上限时立即返回 ErrFrameTooLarge 且不读取 body：这样连接
// 保持同步，调用方仍可发错误响应后关闭连接。对端在帧边界前断开返回
// ErrPeerClosed；截断、零长度或非法 JSON 返回 ErrBadFrame。
func ReadFrame(r io.Reader) (Envelope, error) {
	var header [frameHeaderBytes]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		if errors.Is(err, io.EOF) {
			return Envelope{}, ErrPeerClosed
		}
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return Envelope{}, ErrBadFrame
		}
		return Envelope{}, err
	}
	length := binary.BigEndian.Uint32(header[:])
	if length == 0 {
		return Envelope{}, ErrBadFrame
	}
	if length > MaxFrameBytes {
		return Envelope{}, ErrFrameTooLarge
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return Envelope{}, ErrBadFrame
		}
		return Envelope{}, err
	}
	var env Envelope
	if err := json.Unmarshal(payload, &env); err != nil {
		return Envelope{}, ErrBadFrame
	}
	return env, nil
}

// ValidateRequest 校验请求帧的版本、请求 ID、命令与「无参数」约束。
//
// 返回的错误都带稳定错误码，调用方直接回显给对端，不做二次翻译。
func ValidateRequest(env Envelope) error {
	if env.Version != ProtocolVersion {
		return ErrVersionMismatch
	}
	if !validRequestID(env.ID) {
		return ErrInvalidRequestID
	}
	switch env.Command {
	case CommandOpenWindow, CommandShutdown, CommandServiceStatus:
	default:
		return ErrUnknownCommand
	}
	if len(env.Payload) > 0 || env.Error != nil {
		return ErrUnexpectedPayload
	}
	return nil
}

func validRequestID(id string) bool {
	if id == "" || len(id) > MaxRequestIDBytes || strings.TrimSpace(id) != id {
		return false
	}
	for _, r := range id {
		if r > unicode.MaxASCII || unicode.IsControl(r) || unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

// NewOKResponse 构造成功响应。payload 为 nil 时省略 payload 字段。
func NewOKResponse(id string, cmd Command, payload any) Envelope {
	env := Envelope{Version: ProtocolVersion, ID: responseID(id), Command: normalizeCommand(cmd)}
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return NewErrorResponse(id, cmd, &ProtocolError{Code: CodeInternalError, Message: "编码 IPC 响应失败"})
		}
		env.Payload = encoded
	}
	return env
}

// NewErrorResponse 构造带稳定错误码的错误响应；protocolErr 不是协议错误时
// 退化为 internal_error，调用方不得把内部错误文本泄漏给对端。
//
// 请求 ID 或命令非法时响应里回显空值，不把对端发来的任意字符串原样反射回去。
func NewErrorResponse(id string, cmd Command, protocolErr error) Envelope {
	var typed *ProtocolError
	if !errors.As(protocolErr, &typed) {
		typed = &ProtocolError{Code: CodeInternalError, Message: "IPC 内部错误"}
	}
	return Envelope{Version: ProtocolVersion, ID: responseID(id), Command: normalizeCommand(cmd), Error: typed}
}

func responseID(id string) string {
	if !validRequestID(id) {
		return ""
	}
	return id
}

func normalizeCommand(cmd Command) Command {
	switch cmd {
	case CommandOpenWindow, CommandShutdown, CommandServiceStatus:
		return cmd
	default:
		return ""
	}
}
