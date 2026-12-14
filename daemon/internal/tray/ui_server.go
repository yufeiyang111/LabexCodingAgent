// 唯一职责：在 127.0.0.1 随机端口托管本地状态 UI、只读 /api/status 与受保护动作接口。
package tray

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"
)

// embeddedUI 是 Vite 构建产物。ui/src/ 下的 Vue 源码要先 npm run build
// 才会生成 ui/dist/，缺失时 go build 会直接失败。
//
//go:embed all:ui/dist
var embeddedUI embed.FS

// ActionError 描述 HTTP 动作处理返回的稳定错误码与状态码。
type ActionError struct {
	StatusCode int
	Code       string
	Message    string
}

func (e *ActionError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// UIServerOptions 配置本地 UI HTTP 服务的会话管理器与动作回调。
type UIServerOptions struct {
	// Port 是优先监听的固定端口；0 表示随机端口。
	//
	// 固定端口的唯一目的是让页面 Origin 稳定，localStorage 里的本机偏好
	// （主题、侧栏宽度、上次打开的标签与光标）才能跨重启读回。
	Port           int
	Sessions       *UISessionManager
	OnSync         func(ctx context.Context) error
	BeforeShutdown func() bool
	OnShutdown     func()
	// Stats 是累计统计的只读数据源；nil 时 /api/stats 返回 stats_unavailable。
	Stats *StatsStore
	// 设置页接口（批次一）：nil 时对应接口返回 503，不伪造成功。
	OnPair          func(ctx context.Context, req PairRequest) (PairResult, *ActionError)
	OnUnpair        func(ctx context.Context) (UnpairResult, *ActionError)
	OnReadSettings  func(ctx context.Context) (SettingsSnapshot, *ActionError)
	OnWriteSettings func(ctx context.Context, update SettingsUpdate) (SettingsUpdateResult, *ActionError)
	OnCleanStorage  func(ctx context.Context, req StorageCleanRequest) (StorageCleanResult, *ActionError)
	// 账号认证代理（批次二，复用 CapabilitySettings）：nil 时返回 503。
	Account *AccountHandlers
	// OpenURL 用于第三方登录时拉起系统默认浏览器；nil 回落 OSLauncher。
	OpenURL func(string) error
}

// UIServer 托管内嵌静态界面、只读 /api/status 以及受会话保护的动作接口。
//
// 安全边界：仅绑定 127.0.0.1 随机端口，严格校验精确 loopback Host 与 Origin，
// 拒绝 localhost 别名与 OPTIONS，且任何状态视图和错误响应均不包含秘密或摘要。
type UIServer struct {
	listener     net.Listener
	server       *http.Server
	url          string
	sessions     *UISessionManager
	done         chan struct{}
	shutdownOnce sync.Once
	shutdownErr  error
}

// StartUIServer 启动仅暴露静态资源与只读 /api/status 的本地 HTTP UI。
func StartUIServer(hub *StateHub) (*UIServer, error) {
	return StartUIServerWithOptions(hub, UIServerOptions{})
}

// StartUIServerWithOptions 启动带会话与动作回调的本地 HTTP UI。
func StartUIServerWithOptions(hub *StateHub, opts UIServerOptions) (*UIServer, error) {
	listener, err := listenUISocket(opts.Port)
	if err != nil {
		return nil, fmt.Errorf("listen local ui: %w", err)
	}
	subFS, err := fs.Sub(embeddedUI, "ui/dist")
	if err != nil {
		_ = listener.Close()
		return nil, fmt.Errorf("embed ui fs: %w", err)
	}
	addr := listener.Addr().String()
	baseURL := "http://" + addr + "/"

	handler := newUIServerHandler(addr, hub, subFS, opts)
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: DefaultHTTPReadHeaderTimeout,
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if serveErr := srv.Serve(listener); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			_ = serveErr
		}
	}()

	return &UIServer{
		listener: listener,
		server:   srv,
		url:      baseURL,
		sessions: opts.Sessions,
		done:     done,
	}, nil
}

// URL 返回本地状态 UI 根地址（形如 http://127.0.0.1:12345/）。
func (s *UIServer) URL() string {
	return s.url
}

// Sessions 返回当前服务绑定的内存会话管理器（只读配置路径下可能为 nil）。
func (s *UIServer) Sessions() *UISessionManager {
	if s == nil {
		return nil
	}
	return s.sessions
}

// Shutdown 优雅关闭本地 HTTP 服务器，并等待 Serve 循环完全退出；可重复调用。
func (s *UIServer) Shutdown(ctx context.Context) error {
	if s == nil || s.server == nil {
		return nil
	}
	s.shutdownOnce.Do(func() {
		err := s.server.Shutdown(ctx)
		if err != nil {
			_ = s.server.Close()
		}
		if s.sessions != nil {
			s.sessions.Close()
		}
		if s.done != nil {
			<-s.done
		}
		s.shutdownErr = err
	})
	return s.shutdownErr
}

func newUIServerHandler(listenAddr string, hub *StateHub, staticFS fs.FS, opts UIServerOptions) http.Handler {
	_, port, _ := net.SplitHostPort(listenAddr)
	expectedHost := "127.0.0.1:" + port
	expectedOrigin := "http://" + expectedHost
	fileServer := http.FileServer(http.FS(staticFS))
	captchaCache := newCaptchaImageCache()
	oauthStore := newOAuthFlowStore()
	var shutdownOnce sync.Once

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		applySecurityHeaders(w)

		if !validHostHeader(r, expectedHost) {
			writeAPIError(w, http.StatusForbidden, "forbidden_host", "非法的 Host 请求头")
			return
		}
		rawPath := r.URL.Path
		if rawPath == "/api/account/oauth/callback" {
			if len(r.Header.Values("Origin")) > 0 {
				writeAPIError(w, http.StatusForbidden, "forbidden_origin", "回调请求不得携带跨域 Origin")
				return
			}
			if hub != nil && !hub.AcceptingRequests() {
				writeAPIError(w, http.StatusServiceUnavailable, "service_stopping", "service is shutting down")
				return
			}
			serveAccountOAuthCallback(w, r, hub, opts, oauthStore)
			return
		}
		hasOrigin, ok := validOptionalOriginAndFetchSite(r, expectedOrigin)
		if !ok {
			writeAPIError(w, http.StatusForbidden, "forbidden_origin", "拒绝非本机精确来源请求")
			return
		}
		if r.Method == http.MethodOptions {
			writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "不支持 OPTIONS 预检请求")
			return
		}
		if hub != nil && !hub.AcceptingRequests() {
			writeAPIError(w, http.StatusServiceUnavailable, "service_stopping", "service is shutting down")
			return
		}

		cleanPath := path.Clean("/" + rawPath)
		switch rawPath {
		case "/api/status":
			if !requireHTTPMethod(w, r, http.MethodGet, http.MethodHead) {
				return
			}
			serveStatus(w, r, hub)
		case "/api/stats":
			if !requireHTTPMethod(w, r, http.MethodGet, http.MethodHead) {
				return
			}
			serveStats(w, r, opts.Stats)
		case "/api/session":
			if !requirePostWithOrigin(w, r, hasOrigin) {
				return
			}
			serveSessionExchange(w, r, opts.Sessions)
		case "/api/sync":
			if !requirePostWithOrigin(w, r, hasOrigin) {
				return
			}
			serveSyncAction(w, r, opts)
		case "/api/shutdown":
			if !requirePostWithOrigin(w, r, hasOrigin) {
				return
			}
			serveShutdownAction(w, r, hub, opts, &shutdownOnce)
		case "/api/pair":
			if !requirePostWithOrigin(w, r, hasOrigin) {
				return
			}
			servePairAction(w, r, opts)
		case "/api/unpair":
			if !requirePostWithOrigin(w, r, hasOrigin) {
				return
			}
			serveUnpairAction(w, r, opts)
		case "/api/settings":
			switch r.Method {
			case http.MethodGet:
				serveSettingsRead(w, r, opts)
			case http.MethodPost:
				if !hasOrigin {
					writeAPIError(w, http.StatusForbidden, "forbidden_origin", "状态变更请求必须携带精确的本机 Origin")
					return
				}
				serveSettingsUpdate(w, r, opts)
			default:
				writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
			}
		case "/api/storage/clean":
			if !requirePostWithOrigin(w, r, hasOrigin) {
				return
			}
			serveStorageClean(w, r, opts)
		case "/api/workspace/tree", "/api/workspace/find", "/api/workspace/file",
			"/api/workspace/mkdir", "/api/workspace/rename", "/api/workspace/move", "/api/workspace/delete":
			routeWorkspace(w, r, hub, opts, hasOrigin)
		case "/api/workspace/reveal":
			serveWorkspaceReveal(w, r, hub, opts, hasOrigin)
		case "/api/workspaces", "/api/workspaces/pick",
			"/api/workspaces/local/add", "/api/workspaces/local/touch", "/api/workspaces/local/remove":
			routeWorkspaces(w, r, hub, opts, hasOrigin)
		default:
			if strings.HasPrefix(rawPath, "/api/account/") {
				routeAccount(w, r, hub, opts, captchaCache, oauthStore, hasOrigin)
				return
			}
			if strings.HasPrefix(rawPath, "/api") || strings.HasPrefix(cleanPath, "/api") {
				writeAPIError(w, http.StatusNotFound, "not_found", "接口不存在")
				return
			}
			if !requireHTTPMethod(w, r, http.MethodGet, http.MethodHead) {
				return
			}
			fileServer.ServeHTTP(w, r)
		}
	})
}

func serveStatus(w http.ResponseWriter, r *http.Request, hub *StateHub) {
	var snap Snapshot
	if hub != nil {
		snap = hub.Snapshot()
	}
	writeJSONResponse(w, http.StatusOK, snap, r.Method == http.MethodHead, false)
}

func serveSessionExchange(w http.ResponseWriter, r *http.Request, sessions *UISessionManager) {
	bodyBytes, ok := readValidatedJSONPostBody(w, r)
	if !ok {
		return
	}
	var payload struct {
		Bootstrap string `json:"bootstrap"`
	}
	dec := json.NewDecoder(bytes.NewReader(bodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&payload); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "请求体必须是合法 JSON")
		return
	}
	if hasTrailingJSONToken(dec) || !isWellFormedSecret(payload.Bootstrap) {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "请求参数格式非法")
		return
	}
	if sessions == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "session_unavailable", "当前运行模式未启用 UI 会话管理")
		return
	}

	secret, info, err := sessions.ExchangeBootstrap(payload.Bootstrap)
	if err != nil {
		switch {
		case errors.Is(err, ErrBootstrapExpired):
			writeAPIError(w, http.StatusUnauthorized, "bootstrap_expired", ErrBootstrapExpired.Error())
		case errors.Is(err, ErrSessionRevoked):
			writeAPIError(w, http.StatusUnauthorized, "bootstrap_revoked", ErrSessionRevoked.Error())
		default:
			writeAPIError(w, http.StatusUnauthorized, "invalid_bootstrap", ErrInvalidBootstrap.Error())
		}
		return
	}

	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    secret,
		Path:     "/api",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
	writeJSONResponse(w, http.StatusOK, struct {
		Authenticated bool                `json:"authenticated"`
		Capabilities  []SessionCapability `json:"capabilities"`
		ExpiresAt     time.Time           `json:"expiresAt"`
	}{
		Authenticated: true,
		Capabilities:  info.Capabilities,
		ExpiresAt:     info.ExpiresAt,
	}, false, false)
}

func serveSyncAction(w http.ResponseWriter, r *http.Request, opts UIServerOptions) {
	if !requireAuthorizedEmptyJSONAction(w, r, opts.Sessions, CapabilitySync) {
		return
	}
	if opts.OnSync == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "sync_unavailable", "当前未启用本机同步入口")
		return
	}
	if err := opts.OnSync(r.Context()); err != nil {
		var actionErr *ActionError
		if errors.As(err, &actionErr) {
			writeAPIError(w, actionErr.StatusCode, actionErr.Code, actionErr.Message)
			return
		}
		writeAPIError(w, http.StatusInternalServerError, "sync_failed", err.Error())
		return
	}
	writeJSONResponse(w, http.StatusAccepted, struct {
		Accepted  bool   `json:"accepted"`
		Completed bool   `json:"completed"`
		Status    string `json:"status"`
		Message   string `json:"message"`
	}{
		Accepted:  true,
		Completed: false,
		Status:    "accepted",
		Message:   "同步请求已接受，正在向云端发起拉取；请通过状态视图查看完成或失败结果",
	}, false, false)
}

func serveShutdownAction(w http.ResponseWriter, r *http.Request, hub *StateHub, opts UIServerOptions, shutdownOnce *sync.Once) {
	if !requireAuthorizedEmptyJSONAction(w, r, opts.Sessions, CapabilityShutdown) {
		return
	}
	if hub != nil && !hub.AcceptingRequests() {
		writeAPIError(w, http.StatusServiceUnavailable, "service_stopping", "service is shutting down")
		return
	}
	if opts.BeforeShutdown != nil && !opts.BeforeShutdown() {
		writeAPIError(w, http.StatusServiceUnavailable, "service_stopping", "service is shutting down")
		return
	}

	writeJSONResponse(w, http.StatusAccepted, struct {
		Stopping bool   `json:"stopping"`
		Status   string `json:"status"`
		Message  string `json:"message"`
	}{
		Stopping: true,
		Status:   "stopping",
		Message:  "正在停止后台服务",
	}, false, true)

	if opts.OnShutdown != nil {
		shutdownOnce.Do(func() {
			go opts.OnShutdown()
		})
	}
}
