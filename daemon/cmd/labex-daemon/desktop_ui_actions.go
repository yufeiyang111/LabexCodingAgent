package main

import (
	"context"
	"errors"
	"net/http"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	daemonsync "github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

// uiServerOptions 返回绑定到 desktopService 单一状态/生命周期的本机 HTTP UI 配置。
func (s *desktopService) uiServerOptions(onShutdown func()) tray.UIServerOptions {
	return tray.UIServerOptions{
		Sessions:       s.sessions,
		OnSync:         s.triggerSyncFromUI,
		BeforeShutdown: s.tryStopAccepting,
		OnShutdown:     onShutdown,
	}
}

// beginUIHostSession 为未来由 service 创建并监督的 UI host 颁发一次性短时 bootstrap 授权。
//
// 该入口仅在进程内存中供 service 侧内部宿主生命周期使用，不通过 launcher IPC 或公开 HTTP 暴露。
func (s *desktopService) beginUIHostSession(capabilities ...tray.SessionCapability) (tray.HostSessionGrant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping || s.sessions == nil {
		return tray.HostSessionGrant{}, desktop.ErrServiceStopping
	}
	if len(capabilities) == 0 {
		capabilities = []tray.SessionCapability{tray.CapabilitySync, tray.CapabilityShutdown}
	}
	return s.sessions.IssueBootstrap("", capabilities...)
}

// endUIHostSession 在 UI host 正常关闭或异常退出后撤销对应 bootstrap 与 session。
func (s *desktopService) endUIHostSession(hostID string) {
	if s == nil || s.sessions == nil || hostID == "" {
		return
	}
	s.sessions.RevokeHost(hostID)
}

func (s *desktopService) configureOpenWindow(fn func() error) {
	s.mu.Lock()
	s.openWindow = fn
	s.status.WindowHostAvailable = fn != nil
	s.mu.Unlock()
}

func (s *desktopService) handleOpenWindow(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return desktop.ErrServiceStopping
	}
	if !s.trackWorkAllowed() {
		return desktop.ErrServiceStopping
	}
	s.mu.Lock()
	fn := s.openWindow
	s.mu.Unlock()
	if fn == nil {
		return desktop.ErrWindowHostUnavailable
	}
	return fn()
}

// triggerSyncFromUI 通过 G3 权威 PullAll 入口发起全绑定项目同步，并把状态约束映射成稳定动作错误。
func (s *desktopService) triggerSyncFromUI(_ context.Context) error {
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return &tray.ActionError{
			StatusCode: http.StatusServiceUnavailable,
			Code:       string(desktop.CodeServiceStopping),
			Message:    "desktop-service 正在退出，不再接受同步请求",
		}
	}
	rt := s.runtime
	status := s.status
	if rt != nil {
		s.workWg.Add(1)
	}
	s.mu.Unlock()

	if rt == nil {
		return mapUnavailableRuntimeError(status)
	}
	defer s.workWg.Done()

	if rt.closed.Load() {
		return &tray.ActionError{
			StatusCode: http.StatusServiceUnavailable,
			Code:       "service_not_ready",
			Message:    "同步运行时正在切换或停止，请稍后再试",
		}
	}

	syncCtx, cancel := context.WithTimeout(rt.context(), daemonsync.Timeout)
	defer cancel()

	if err := pullAllBindings(syncCtx, rt.syncClient, rt.bindings); err != nil {
		return mapPullError(err, status)
	}
	return nil
}

func mapUnavailableRuntimeError(status desktop.ServiceStatus) *tray.ActionError {
	if status.ErrorCode != "" {
		code := status.ErrorCode
		httpStatus := http.StatusConflict
		if code == desktop.StatusErrorCredentialStore || code == desktop.StatusErrorChannel {
			httpStatus = http.StatusServiceUnavailable
		}
		msg := status.ErrorMessage
		if msg == "" {
			msg = "当前无法启动同步"
		}
		return &tray.ActionError{
			StatusCode: httpStatus,
			Code:       code,
			Message:    msg,
		}
	}
	if !status.PairedKnown {
		return &tray.ActionError{
			StatusCode: http.StatusServiceUnavailable,
			Code:       "status_unknown",
			Message:    "正在读取本机凭据状态，请稍后再试",
		}
	}
	if !status.Paired {
		return &tray.ActionError{
			StatusCode: http.StatusConflict,
			Code:       "not_paired",
			Message:    "本机尚未配对，请先运行 labex-daemon pair",
		}
	}
	return &tray.ActionError{
		StatusCode: http.StatusServiceUnavailable,
		Code:       "service_not_ready",
		Message:    "设备连接尚未就绪，请稍后再试",
	}
}

func mapPullError(err error, status desktop.ServiceStatus) *tray.ActionError {
	switch {
	case errors.Is(err, daemonsync.ErrSyncBusy):
		return &tray.ActionError{
			StatusCode: http.StatusConflict,
			Code:       "sync_busy",
			Message:    "同步正在进行中，请稍候",
		}
	case errors.Is(err, daemonsync.ErrNoBindings):
		return &tray.ActionError{
			StatusCode: http.StatusConflict,
			Code:       "no_bindings",
			Message:    "尚未绑定本地目录，无法同步",
		}
	case errors.Is(err, daemonsync.ErrSyncNotConnected), errors.Is(err, daemonsync.ErrSyncDetached):
		msg := "设备当前离线，无法向云端拉取变更"
		if status.ConnectionState == device.StatePending {
			msg = "设备尚未在网页端确认，当前离线无法同步"
		}
		return &tray.ActionError{
			StatusCode: http.StatusServiceUnavailable,
			Code:       "device_offline",
			Message:    msg,
		}
	}

	var lifecycleErr *daemonsync.LifecycleError
	if errors.As(err, &lifecycleErr) && lifecycleErr.Kind == daemonsync.ErrorTransport {
		return &tray.ActionError{
			StatusCode: http.StatusServiceUnavailable,
			Code:       "device_offline",
			Message:    "发送同步请求失败，设备连接可能已断开",
		}
	}
	return &tray.ActionError{
		StatusCode: http.StatusConflict,
		Code:       "sync_failed",
		Message:    err.Error(),
	}
}
