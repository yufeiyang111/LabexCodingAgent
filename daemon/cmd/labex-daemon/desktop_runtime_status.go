package main

import (
	"errors"
	stdlog "log"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
)

// serviceStatusError 是一个可投影到 ServiceStatus 的可恢复错误。
type serviceStatusError struct {
	code string
	err  error
}

func (e *serviceStatusError) Error() string {
	if e == nil || e.err == nil {
		return ""
	}
	return e.err.Error()
}

func (e *serviceStatusError) Unwrap() error { return e.err }

// statusError 把错误归类成稳定错误码；无法归类时用通用错误码，不暴露细节。
func statusError(code string, err error) *serviceStatusError {
	return &serviceStatusError{code: code, err: err}
}

// mapChannelFatal 把 Channel 的不可恢复退出原因映射成状态错误码。
func mapChannelFatal(err error) *serviceStatusError {
	switch {
	case errors.Is(err, device.ErrDeviceRevoked):
		return statusError(desktop.StatusErrorRevoked, err)
	case errors.Is(err, device.ErrProtocolOutOfRange):
		return statusError(desktop.StatusErrorProtocol, err)
	default:
		return statusError(desktop.StatusErrorChannel, err)
	}
}

// sanitizeStatusMessage 把内部错误压成一句不含路径与凭据的说明。
func sanitizeStatusMessage(err error) string {
	if err == nil {
		return ""
	}
	var statusErr *serviceStatusError
	if errors.As(err, &statusErr) {
		return statusErr.userMessage()
	}
	return "运行时出错，稍后自动重试"
}

func (e *serviceStatusError) userMessage() string {
	switch e.code {
	case desktop.StatusErrorCredentialStore:
		return "系统凭据库不可用，无法读取设备凭据"
	case desktop.StatusErrorConfig:
		return "本地配置无法读取或解析"
	case desktop.StatusErrorBindingConflict:
		return "本地目录绑定冲突，请检查配置"
	case desktop.StatusErrorDirectoryLock:
		return "绑定目录已被另一个 daemon 占用"
	case desktop.StatusErrorChannel:
		return "设备连接初始化失败，稍后自动重试"
	case desktop.StatusErrorRevoked:
		return "设备已被吊销，请重新配对"
	case desktop.StatusErrorProtocol:
		return "协议版本不兼容，请升级 labex-daemon"
	default:
		return "运行时出错，稍后自动重试"
	}
}

// logStatusError 记录真实错误到日志；状态投影只显示脱敏后的一句话。
func logStatusError(context string, err error) {
	if err == nil {
		return
	}
	stdlog.Printf("[service] %s：%v", context, err)
}

var errServiceStopping = errors.New("desktop-service 正在退出")
var errRuntimeNotReady = errors.New("同步运行时尚未就绪")

// ensureReady 报告运行时是否可用于新的同步工作。
func (r *pairedRuntime) ensureReady() error {
	if r == nil {
		return errRuntimeNotReady
	}
	if r.closed.Load() {
		return errServiceStopping
	}
	return nil
}
