package main

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	daemonsync "github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

// uiPairTimeout 与 CLI pair 保持一致：配对要过一次网络往返。
const uiPairTimeout = 30 * time.Second

// defaultUIHostCapabilities 是桌面窗口会话的默认权限集合
// （同步、退出、配对、设置、工作台读写）。
var defaultUIHostCapabilities = []tray.SessionCapability{
	tray.CapabilitySync,
	tray.CapabilityShutdown,
	tray.CapabilityPair,
	tray.CapabilitySettings,
	tray.CapabilityWorkspaceRead,
	tray.CapabilityWorkspaceWrite,
}

// uiServerOptions 返回绑定到 desktopService 单一状态/生命周期的本机 HTTP UI 配置。
func (s *desktopService) uiServerOptions(onShutdown func()) tray.UIServerOptions {
	s.mu.Lock()
	stats := s.stats
	s.mu.Unlock()
	return tray.UIServerOptions{
		// 固定端口让页面 Origin 稳定：localStorage 里的本机偏好要跨重启读回。
		Port:            tray.DefaultUIPort,
		Sessions:        s.sessions,
		OnSync:          s.triggerSyncFromUI,
		BeforeShutdown:  s.tryStopAccepting,
		OnShutdown:      onShutdown,
		Stats:           stats,
		OnPair:          s.uiPair,
		OnUnpair:        s.uiUnpair,
		OnReadSettings:  s.uiReadSettings,
		OnWriteSettings: s.uiWriteSettings,
		OnCleanStorage:  s.uiCleanStorage,
		Account:         s.accountHandlers(),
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
		capabilities = defaultUIHostCapabilities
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

// uiPair 处理 POST /api/pair：直接调 device.PairingClient.PairAndStore。
//
// 配对码规范化（去连字符与空格、转大写、校验 8 位）已在 Pair 里，这里与 UI 都不重复实现。
func (s *desktopService) uiPair(ctx context.Context, req tray.PairRequest) (tray.PairResult, *tray.ActionError) {
	if !s.trackWorkAllowed() {
		return tray.PairResult{}, &tray.ActionError{
			StatusCode: http.StatusServiceUnavailable,
			Code:       string(desktop.CodeServiceStopping),
			Message:    "desktop-service 正在退出，不再接受配对请求",
		}
	}
	if _, err := s.store.Load(); err == nil {
		return tray.PairResult{}, &tray.ActionError{
			StatusCode: http.StatusConflict,
			Code:       "already_paired",
			Message:    "本机已配对，请先解除配对",
		}
	} else if !errors.Is(err, device.ErrNoCredentials) {
		return tray.PairResult{}, &tray.ActionError{
			StatusCode: http.StatusServiceUnavailable,
			Code:       desktop.StatusErrorCredentialStore,
			Message:    "系统凭据库不可用，无法配对",
		}
	}

	client := &device.PairingClient{BaseURL: req.ServerURL}
	pairCtx, cancel := context.WithTimeout(ctx, uiPairTimeout)
	defer cancel()
	credentials, err := client.PairAndStore(pairCtx, req.Code, s.store)
	if err != nil {
		switch {
		case errors.Is(err, device.ErrPairCodeRejected):
			return tray.PairResult{}, &tray.ActionError{
				StatusCode: http.StatusBadRequest,
				Code:       "pair_rejected",
				Message:    err.Error(),
			}
		case errors.Is(err, device.ErrPairingUnavailable):
			return tray.PairResult{}, &tray.ActionError{
				StatusCode: http.StatusServiceUnavailable,
				Code:       "pairing_unavailable",
				Message:    "无法连接服务端完成配对，请稍后重试",
			}
		default:
			logStatusError("界面配对失败", err)
			return tray.PairResult{}, &tray.ActionError{
				StatusCode: http.StatusInternalServerError,
				Code:       "pair_failed",
				Message:    "配对失败，请查看后台日志",
			}
		}
	}

	s.refreshHub()
	return tray.PairResult{
		Paired:     true,
		DeviceID:   credentials.DeviceID,
		DeviceName: credentials.DeviceName,
		ServerURL:  credentials.ServerURL,
	}, nil
}

// uiUnpair 处理 POST /api/unpair：只删本机凭据，不调用服务端吊销。
//
// 运行时收尾交给 supervisor 下一轮（读到无凭据即 dropToUnpaired）；
// 这里只立刻刷新只读投影，让页面马上看到未配对。
func (s *desktopService) uiUnpair(context.Context) (tray.UnpairResult, *tray.ActionError) {
	if !s.trackWorkAllowed() {
		return tray.UnpairResult{}, &tray.ActionError{
			StatusCode: http.StatusServiceUnavailable,
			Code:       string(desktop.CodeServiceStopping),
			Message:    "desktop-service 正在退出，不再接受解除配对请求",
		}
	}
	if _, err := s.store.Load(); err != nil {
		if errors.Is(err, device.ErrNoCredentials) {
			return tray.UnpairResult{}, &tray.ActionError{
				StatusCode: http.StatusConflict,
				Code:       "not_paired",
				Message:    "本机尚未配对",
			}
		}
		return tray.UnpairResult{}, &tray.ActionError{
			StatusCode: http.StatusServiceUnavailable,
			Code:       desktop.StatusErrorCredentialStore,
			Message:    "系统凭据库不可用，无法解除配对",
		}
	}
	if err := s.store.Clear(); err != nil {
		logStatusError("界面解除配对失败", err)
		return tray.UnpairResult{}, &tray.ActionError{
			StatusCode: http.StatusServiceUnavailable,
			Code:       desktop.StatusErrorCredentialStore,
			Message:    "清除本机凭据失败，请检查系统凭据库",
		}
	}

	s.refreshHub()
	return tray.UnpairResult{Paired: false}, nil
}

// uiReadSettings 处理 GET /api/settings。
func (s *desktopService) uiReadSettings(context.Context) (tray.SettingsSnapshot, *tray.ActionError) {
	snapshot, err := tray.ReadSettings(s.stateDir)
	if err != nil {
		return tray.SettingsSnapshot{}, asUIActionError(err, "settings_failed", "读取设置失败")
	}
	return snapshot, nil
}

// uiWriteSettings 处理 POST /api/settings。
func (s *desktopService) uiWriteSettings(_ context.Context, update tray.SettingsUpdate) (tray.SettingsUpdateResult, *tray.ActionError) {
	result, err := tray.ApplySettings(s.stateDir, update)
	if err != nil {
		return tray.SettingsUpdateResult{}, asUIActionError(err, "settings_failed", "写入设置失败")
	}
	return result, nil
}

// uiCleanStorage 处理 POST /api/storage/clean。
func (s *desktopService) uiCleanStorage(_ context.Context, req tray.StorageCleanRequest) (tray.StorageCleanResult, *tray.ActionError) {
	s.mu.Lock()
	stats := s.stats
	s.mu.Unlock()

	result, err := tray.CleanStorage(s.stateDir, stats, req)
	if err != nil {
		return tray.StorageCleanResult{}, asUIActionError(err, "clean_failed", "清理失败")
	}
	return result, nil
}

// refreshHub 立刻重读权威来源，让只读投影跟上配对状态变化。
func (s *desktopService) refreshHub() {
	s.mu.Lock()
	hub := s.hub
	s.mu.Unlock()
	if hub != nil {
		hub.RefreshFromSources()
	}
}

// asUIActionError 把 tray 设置层错误映射成稳定动作错误；底层细节只进日志。
func asUIActionError(err error, fallbackCode, fallbackMessage string) *tray.ActionError {
	var actionErr *tray.ActionError
	if errors.As(err, &actionErr) {
		return actionErr
	}
	logStatusError("本机 UI 设置接口失败", err)
	return &tray.ActionError{
		StatusCode: http.StatusInternalServerError,
		Code:       fallbackCode,
		Message:    fallbackMessage,
	}
}
