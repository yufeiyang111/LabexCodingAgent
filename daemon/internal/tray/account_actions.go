// 唯一职责：桌面端本地账号认证代理（GET /state、POST /login /register /logout、GET /captcha 与同源图片代理）。
//
// 复用 CapabilitySettings，不新增 capability；页面处于 CSP default-src 'self' 且禁用 data: 图片，
// 因此后端返回的 data:image/png;base64,... 在这里解码成同源 /api/account/captcha/image?id=... 提供。
package tray

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// AccountHandlers 封装 daemon 对本地 UI 暴露的账号认证回调。
type AccountHandlers struct {
	State           func(ctx context.Context) (AccountStateResult, *ActionError)
	Login           func(ctx context.Context, req AccountLoginRequest) (AccountStateResult, *ActionError)
	Register        func(ctx context.Context, req AccountRegisterRequest) (AccountStateResult, *ActionError)
	Logout          func(ctx context.Context) (AccountStateResult, *ActionError)
	Captcha         func(ctx context.Context, req AccountCaptchaRequest) (AccountCaptchaChallenge, *ActionError)
	AuthConfig      func(ctx context.Context, serverURL string) (AccountAuthConfig, *ActionError)
	ResolveServer   func(raw string) string
	CompleteOAuth   func(ctx context.Context, serverURL, oauthCode string) (AccountStateResult, *ActionError)
	Projects        func(ctx context.Context) (CloudProjectsResponse, *ActionError)
	TransferProject func(ctx context.Context, req CloudProjectTransferRequest) (CloudProjectTransferResult, *ActionError)
}

// AccountStateResult 是返回给页面的脱敏账号状态（绝不含 JWT token）。
type AccountStateResult struct {
	LoggedIn         bool   `json:"loggedIn"`
	UserID           int64  `json:"userId,omitempty"`
	Username         string `json:"username,omitempty"`
	DisplayName      string `json:"displayName,omitempty"`
	ServerURL        string `json:"serverUrl,omitempty"`
	DefaultServerURL string `json:"defaultServerUrl,omitempty"`
	ExpiresAt        string `json:"expiresAt,omitempty"`
	LastVerifyError  string `json:"lastVerifyError,omitempty"`
	HasAvatar        bool   `json:"hasAvatar"`
	AvatarVersion    int64  `json:"avatarVersion,omitempty"`
}

// AccountLoginRequest 对应 POST /api/account/login 的请求体。
type AccountLoginRequest struct {
	ServerURL   string `json:"serverUrl,omitempty"`
	Username    string `json:"username"`
	Password    string `json:"password"`
	CaptchaID   string `json:"captchaId,omitempty"`
	CaptchaCode string `json:"captchaCode,omitempty"`
}

// String 与 GoString 对密码字段脱敏。
func (r AccountLoginRequest) String() string {
	return fmt.Sprintf("AccountLoginRequest{ServerURL:%q, Username:%q, Password:[REDACTED]}", r.ServerURL, r.Username)
}

func (r AccountLoginRequest) GoString() string { return r.String() }

// AccountRegisterRequest 对应 POST /api/account/register 的请求体（与后端 AuthRequest 对齐）。
type AccountRegisterRequest struct {
	ServerURL   string `json:"serverUrl,omitempty"`
	Username    string `json:"username"`
	Email       string `json:"email,omitempty"`
	DisplayName string `json:"displayName,omitempty"`
	Password    string `json:"password"`
	InviteCode  string `json:"inviteCode,omitempty"`
	CaptchaID   string `json:"captchaId,omitempty"`
	CaptchaCode string `json:"captchaCode,omitempty"`
}

// String 与 GoString 对密码字段脱敏。
func (r AccountRegisterRequest) String() string {
	return fmt.Sprintf("AccountRegisterRequest{ServerURL:%q, Username:%q, Email:%q, Password:[REDACTED]}", r.ServerURL, r.Username, r.Email)
}

func (r AccountRegisterRequest) GoString() string { return r.String() }

// AccountCaptchaRequest 表示请求图形验证码的参数。
type AccountCaptchaRequest struct {
	ServerURL string
	Scene     string
}

// AccountCaptchaChallenge 是回调从云端获得的验证码原始挑战。
type AccountCaptchaChallenge struct {
	CaptchaID        string
	ImageDataURL     string
	ExpiresInSeconds int
}

// AccountCaptchaResult 返回给本机 UI 的同源验证码摘要。
type AccountCaptchaResult struct {
	CaptchaID        string `json:"captchaId"`
	ImageURL         string `json:"imageUrl"`
	ExpiresInSeconds int    `json:"expiresInSeconds"`
}

func routeAccount(w http.ResponseWriter, r *http.Request, hub *StateHub, opts UIServerOptions, cache *captchaImageCache, oauthStore *oauthFlowStore, hasOrigin bool) {
	if routeAccountOAuth(w, r, opts, oauthStore, hasOrigin) {
		return
	}
	switch r.URL.Path {
	case "/api/account/state":
		if !requireHTTPMethod(w, r, http.MethodGet) {
			return
		}
		serveAccountState(w, r, hub, opts)
	case "/api/account/login":
		if !requirePostWithOrigin(w, r, hasOrigin) {
			return
		}
		serveAccountLogin(w, r, hub, opts)
	case "/api/account/register":
		if !requirePostWithOrigin(w, r, hasOrigin) {
			return
		}
		serveAccountRegister(w, r, hub, opts)
	case "/api/account/logout":
		if !requirePostWithOrigin(w, r, hasOrigin) {
			return
		}
		serveAccountLogout(w, r, hub, opts)
	case "/api/account/captcha":
		if !requireHTTPMethod(w, r, http.MethodGet) {
			return
		}
		serveAccountCaptcha(w, r, opts, cache)
	case "/api/account/captcha/image":
		if !requireHTTPMethod(w, r, http.MethodGet) {
			return
		}
		serveAccountCaptchaImage(w, r, opts, cache)
	case "/api/account/avatar":
		switch r.Method {
		case http.MethodGet:
			serveAccountAvatarGet(w, r, hub, opts)
		case http.MethodPost:
			serveAccountAvatarUpload(w, r, hub, opts, hasOrigin)
		default:
			writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
		}
	case "/api/account/avatar/clear":
		if !requirePostWithOrigin(w, r, hasOrigin) {
			return
		}
		serveAccountAvatarClear(w, r, hub, opts)
	case "/api/account/projects":
		if !requireHTTPMethod(w, r, http.MethodGet) {
			return
		}
		serveAccountProjects(w, r, opts)
	case "/api/account/projects/transfer":
		if !requirePostWithOrigin(w, r, hasOrigin) {
			return
		}
		serveAccountProjectTransfer(w, r, opts)
	default:
		writeAPIError(w, http.StatusNotFound, "not_found", "接口不存在")
	}
}

func serveAccountState(w http.ResponseWriter, r *http.Request, hub *StateHub, opts UIServerOptions) {
	if !requireAuthorizedRead(w, r, opts.Sessions, CapabilitySettings) {
		return
	}
	if opts.Account == nil || opts.Account.State == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "account_unavailable", "当前运行模式未启用账号服务")
		return
	}
	res, actionErr := opts.Account.State(r.Context())
	if actionErr != nil {
		writeAPIError(w, actionErr.StatusCode, actionErr.Code, actionErr.Message)
		return
	}
	fillAvatarInfo(hub, &res)
	writeJSONResponse(w, http.StatusOK, res, false, false)
}

func serveAccountLogin(w http.ResponseWriter, r *http.Request, hub *StateHub, opts UIServerOptions) {
	var req AccountLoginRequest
	if !requireAuthorizedJSONAction(w, r, opts.Sessions, CapabilitySettings, &req) {
		return
	}
	if opts.Account == nil || opts.Account.Login == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "account_unavailable", "当前运行模式未启用账号登录")
		return
	}
	res, actionErr := opts.Account.Login(r.Context(), req)
	if actionErr != nil {
		writeAPIError(w, actionErr.StatusCode, actionErr.Code, actionErr.Message)
		return
	}
	fillAvatarInfo(hub, &res)
	writeJSONResponse(w, http.StatusOK, res, false, false)
}

func serveAccountRegister(w http.ResponseWriter, r *http.Request, hub *StateHub, opts UIServerOptions) {
	var req AccountRegisterRequest
	if !requireAuthorizedJSONAction(w, r, opts.Sessions, CapabilitySettings, &req) {
		return
	}
	if opts.Account == nil || opts.Account.Register == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "account_unavailable", "当前运行模式未启用账号注册")
		return
	}
	res, actionErr := opts.Account.Register(r.Context(), req)
	if actionErr != nil {
		writeAPIError(w, actionErr.StatusCode, actionErr.Code, actionErr.Message)
		return
	}
	fillAvatarInfo(hub, &res)
	writeJSONResponse(w, http.StatusOK, res, false, false)
}

func serveAccountLogout(w http.ResponseWriter, r *http.Request, hub *StateHub, opts UIServerOptions) {
	if !requireAuthorizedEmptyJSONAction(w, r, opts.Sessions, CapabilitySettings) {
		return
	}
	if opts.Account == nil || opts.Account.Logout == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "account_unavailable", "当前运行模式未启用账号退出")
		return
	}
	res, actionErr := opts.Account.Logout(r.Context())
	if actionErr != nil {
		writeAPIError(w, actionErr.StatusCode, actionErr.Code, actionErr.Message)
		return
	}
	fillAvatarInfo(hub, &res)
	writeJSONResponse(w, http.StatusOK, res, false, false)
}

func serveAccountCaptcha(w http.ResponseWriter, r *http.Request, opts UIServerOptions, cache *captchaImageCache) {
	if !requireAuthorizedSession(w, r, opts.Sessions, CapabilitySettings) {
		return
	}
	if opts.Account == nil || opts.Account.Captcha == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "account_unavailable", "当前运行模式未启用验证码代理")
		return
	}
	q := r.URL.Query()
	challenge, actionErr := opts.Account.Captcha(r.Context(), AccountCaptchaRequest{
		ServerURL: strings.TrimSpace(q.Get("serverUrl")),
		Scene:     strings.TrimSpace(q.Get("scene")),
	})
	if actionErr != nil {
		writeAPIError(w, actionErr.StatusCode, actionErr.Code, actionErr.Message)
		return
	}
	rawPNG, ok := decodePNGDataURL(challenge.ImageDataURL)
	if !ok || challenge.CaptchaID == "" {
		writeAPIError(w, http.StatusBadGateway, "account_server_unavailable", "无法解析云端返回的图形验证码")
		return
	}
	cache.put(challenge.CaptchaID, rawPNG)
	writeJSONResponse(w, http.StatusOK, AccountCaptchaResult{
		CaptchaID:        challenge.CaptchaID,
		ImageURL:         "/api/account/captcha/image?id=" + url.QueryEscape(challenge.CaptchaID),
		ExpiresInSeconds: challenge.ExpiresInSeconds,
	}, false, false)
}

func serveAccountCaptchaImage(w http.ResponseWriter, r *http.Request, opts UIServerOptions, cache *captchaImageCache) {
	if !requireAuthorizedSession(w, r, opts.Sessions, CapabilitySettings) {
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	raw, ok := cache.get(id)
	if !ok {
		writeAPIError(w, http.StatusNotFound, "captcha_not_found", "验证码图片不存在或已过期")
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

func serveAccountProjects(w http.ResponseWriter, r *http.Request, opts UIServerOptions) {
	if !requireAuthorizedRead(w, r, opts.Sessions, CapabilitySettings) {
		return
	}
	if opts.Account == nil || opts.Account.Projects == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "account_unavailable", "当前运行模式未启用云端项目列表")
		return
	}
	res, actionErr := opts.Account.Projects(r.Context())
	if actionErr != nil {
		writeAPIError(w, actionErr.StatusCode, actionErr.Code, actionErr.Message)
		return
	}
	writeJSONResponse(w, http.StatusOK, res, false, false)
}

func serveAccountProjectTransfer(w http.ResponseWriter, r *http.Request, opts UIServerOptions) {
	var req CloudProjectTransferRequest
	if !requireAuthorizedJSONAction(w, r, opts.Sessions, CapabilitySettings, &req) {
		return
	}
	if opts.Account == nil || opts.Account.TransferProject == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "account_unavailable", "当前运行模式未启用云端项目下载")
		return
	}
	res, actionErr := opts.Account.TransferProject(r.Context(), req)
	if actionErr != nil {
		writeAPIError(w, actionErr.StatusCode, actionErr.Code, actionErr.Message)
		return
	}
	writeJSONResponse(w, http.StatusOK, res, false, false)
}

func decodePNGDataURL(raw string) ([]byte, bool) {
	const prefix = "data:image/png;base64,"
	if !strings.HasPrefix(raw, prefix) {
		return nil, false
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(raw, prefix))
	if err != nil || len(decoded) == 0 || len(decoded) > accountCaptchaMaxImageBytes {
		return nil, false
	}
	return decoded, true
}

type cachedCaptchaImage struct {
	data      []byte
	expiresAt time.Time
	seq       uint64
}

type captchaImageCache struct {
	mu    sync.Mutex
	seq   uint64
	items map[string]cachedCaptchaImage
}

func newCaptchaImageCache() *captchaImageCache {
	return &captchaImageCache{items: map[string]cachedCaptchaImage{}}
}

func (c *captchaImageCache) put(id string, data []byte) {
	if c == nil || id == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	for k, v := range c.items {
		if !now.Before(v.expiresAt) {
			delete(c.items, k)
		}
	}
	for len(c.items) >= accountCaptchaCacheLimit {
		var oldestKey string
		var oldestSeq uint64
		for k, v := range c.items {
			if oldestKey == "" || v.seq < oldestSeq {
				oldestKey = k
				oldestSeq = v.seq
			}
		}
		if oldestKey == "" {
			break
		}
		delete(c.items, oldestKey)
	}
	c.seq++
	c.items[id] = cachedCaptchaImage{
		data:      append([]byte(nil), data...),
		expiresAt: now.Add(accountCaptchaMaxAge),
		seq:       c.seq,
	}
}

func (c *captchaImageCache) get(id string) ([]byte, bool) {
	if c == nil || id == "" {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.items[id]
	if !ok {
		return nil, false
	}
	if !time.Now().Before(entry.expiresAt) {
		delete(c.items, id)
		return nil, false
	}
	return entry.data, true
}
