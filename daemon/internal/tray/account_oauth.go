// 唯一职责：桌面端认证能力探测（/api/account/config）与系统浏览器 OAuth Loopback 授权流 HTTP 路由。
package tray

import (
	"html"
	"net/http"
	"net/url"
	"strings"
)

func routeAccountOAuth(w http.ResponseWriter, r *http.Request, opts UIServerOptions, store *oauthFlowStore, hasOrigin bool) bool {
	switch r.URL.Path {
	case "/api/account/config":
		if !requireHTTPMethod(w, r, http.MethodGet) {
			return true
		}
		serveAccountConfig(w, r, opts)
		return true
	case "/api/account/oauth/start":
		if !requirePostWithOrigin(w, r, hasOrigin) {
			return true
		}
		serveAccountOAuthStart(w, r, opts, store)
		return true
	case "/api/account/oauth/status":
		if !requireHTTPMethod(w, r, http.MethodGet) {
			return true
		}
		serveAccountOAuthStatus(w, r, opts, store)
		return true
	case "/api/account/oauth/cancel":
		if !requirePostWithOrigin(w, r, hasOrigin) {
			return true
		}
		serveAccountOAuthCancel(w, r, opts, store)
		return true
	default:
		return false
	}
}

func serveAccountConfig(w http.ResponseWriter, r *http.Request, opts UIServerOptions) {
	if !requireAuthorizedSession(w, r, opts.Sessions, CapabilitySettings) {
		return
	}
	if opts.Account == nil || opts.Account.AuthConfig == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "account_unavailable", "当前运行模式未启用认证配置查询")
		return
	}
	rawURL := strings.TrimSpace(r.URL.Query().Get("serverUrl"))
	resolved := rawURL
	if resolved == "" && opts.Account.ResolveServer != nil {
		resolved = opts.Account.ResolveServer("")
	}
	cfg, actionErr := opts.Account.AuthConfig(r.Context(), resolved)
	if actionErr != nil {
		writeJSONResponse(w, http.StatusOK, AccountAuthConfig{
			ResolvedServerURL: resolved,
			Error:             actionErr.Message,
		}, false, false)
		return
	}
	cfg.ResolvedServerURL = resolved
	writeJSONResponse(w, http.StatusOK, cfg, false, false)
}

func serveAccountOAuthStart(w http.ResponseWriter, r *http.Request, opts UIServerOptions, store *oauthFlowStore) {
	var req AccountOAuthStartRequest
	if !requireAuthorizedJSONAction(w, r, opts.Sessions, CapabilitySettings, &req) {
		return
	}
	provider := strings.ToLower(strings.TrimSpace(req.Provider))
	if provider != "github" && provider != "google" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "暂不支持的第三方登录方式")
		return
	}
	if opts.Account == nil || opts.Account.AuthConfig == nil || opts.Account.CompleteOAuth == nil || opts.Account.ResolveServer == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "account_unavailable", "当前运行模式未启用第三方登录")
		return
	}
	serverURL := opts.Account.ResolveServer(req.ServerURL)
	cfg, actionErr := opts.Account.AuthConfig(r.Context(), serverURL)
	if actionErr != nil {
		writeAPIError(w, actionErr.StatusCode, actionErr.Code, actionErr.Message)
		return
	}
	if !cfg.DesktopOAuthSupported {
		writeAPIError(w, http.StatusBadRequest, "oauth_desktop_unsupported",
			"当前云端服务版本尚未开启桌面端授权回跳（desktopOAuthSupported=false），请升级服务端后重试或使用账号密码登录")
		return
	}
	if !containsString(cfg.OAuthProviders, provider) {
		writeAPIError(w, http.StatusBadRequest, "account_oauth_not_configured", "云端服务尚未启用该第三方登录方式")
		return
	}
	att, ok := store.create(provider, serverURL)
	if !ok {
		writeAPIError(w, http.StatusInternalServerError, "oauth_state_failed", "生成桌面端授权状态失败")
		return
	}
	desktopCallback := "http://" + r.Host + "/api/account/oauth/callback"
	authURL := strings.TrimRight(serverURL, "/") + "/api/auth/oauth/" + url.PathEscape(provider) +
		"/authorize?desktop_callback=" + url.QueryEscape(desktopCallback) +
		"&desktop_state=" + url.QueryEscape(att.state)

	openURL := opts.OpenURL
	if openURL == nil {
		openURL = (OSLauncher{}).OpenURL
	}
	if err := openURL(authURL); err != nil {
		store.finish(att.id, "failed", "无法拉起系统浏览器进行授权", nil)
		writeAPIError(w, http.StatusInternalServerError, "browser_open_failed", "无法打开系统默认浏览器")
		return
	}
	writeJSONResponse(w, http.StatusOK, AccountOAuthStartResult{
		AttemptID: att.id,
		Provider:  provider,
		Status:    "pending",
	}, false, false)
}

func serveAccountOAuthStatus(w http.ResponseWriter, r *http.Request, opts UIServerOptions, store *oauthFlowStore) {
	if !requireAuthorizedSession(w, r, opts.Sessions, CapabilitySettings) {
		return
	}
	attemptID := strings.TrimSpace(r.URL.Query().Get("attemptId"))
	st, ok := store.status(attemptID)
	if !ok {
		writeAPIError(w, http.StatusNotFound, "oauth_attempt_not_found", "第三方登录请求不存在或已过期")
		return
	}
	writeJSONResponse(w, http.StatusOK, st, false, false)
}

func serveAccountOAuthCancel(w http.ResponseWriter, r *http.Request, opts UIServerOptions, store *oauthFlowStore) {
	var req AccountOAuthCancelRequest
	if !requireAuthorizedJSONAction(w, r, opts.Sessions, CapabilitySettings, &req) {
		return
	}
	store.cancel(strings.TrimSpace(req.AttemptID))
	writeJSONResponse(w, http.StatusOK, map[string]bool{"cancelled": true}, false, false)
}

func serveAccountOAuthCallback(w http.ResponseWriter, r *http.Request, hub *StateHub, opts UIServerOptions, store *oauthFlowStore) {
	if !requireHTTPMethod(w, r, http.MethodGet) {
		return
	}
	q := r.URL.Query()
	desktopState := strings.TrimSpace(q.Get("desktop_state"))
	att, ok := store.consumeByState(desktopState)
	if !ok {
		writeOAuthResultHTML(w, http.StatusBadRequest, false, "授权状态无效或已过期", "请返回 LabexAgent 桌面客户端重新发起登录。")
		return
	}
	if errCode := strings.TrimSpace(q.Get("oauth_error")); errCode != "" {
		msg := mapDesktopOAuthErrorCode(errCode)
		store.finish(att.id, "failed", msg, nil)
		writeOAuthResultHTML(w, http.StatusBadRequest, false, "第三方登录未完成", msg)
		return
	}
	oauthCode := strings.TrimSpace(q.Get("oauth_code"))
	if oauthCode == "" || opts.Account == nil || opts.Account.CompleteOAuth == nil {
		msg := "缺少授权凭证，请返回桌面客户端重试。"
		store.finish(att.id, "failed", msg, nil)
		writeOAuthResultHTML(w, http.StatusBadRequest, false, "第三方登录失败", msg)
		return
	}
	res, actionErr := opts.Account.CompleteOAuth(r.Context(), att.serverURL, oauthCode)
	if actionErr != nil {
		store.finish(att.id, "failed", actionErr.Message, nil)
		writeOAuthResultHTML(w, http.StatusBadRequest, false, "无法完成登录", actionErr.Message)
		return
	}
	fillAvatarInfo(hub, &res)
	store.finish(att.id, "succeeded", "", &res)
	writeOAuthResultHTML(w, http.StatusOK, true, "授权登录成功", "您已登录 LabexAgent 桌面客户端，现在可以关闭此浏览器标签并返回应用。")
}

func containsString(items []string, target string) bool {
	for _, it := range items {
		if strings.EqualFold(strings.TrimSpace(it), target) {
			return true
		}
	}
	return false
}

func mapDesktopOAuthErrorCode(raw string) string {
	switch strings.TrimSpace(raw) {
	case "-1014":
		return "该第三方账号尚未绑定平台账号，请先用账密登录后在网页账号设置中绑定。"
	case "-1009", "-1010":
		return "第三方授权状态或凭证已过期，请返回桌面客户端重试。"
	case "-1008":
		return "云端尚未启用该第三方登录方式。"
	default:
		return "第三方授权未完成，请返回桌面客户端重新尝试。"
	}
}

func writeOAuthResultHTML(w http.ResponseWriter, status int, ok bool, title, message string) {
	accent := "#dc3f4d"
	badge := "授权未完成"
	if ok {
		accent = "#4f46e5"
		badge = "LabexAgent 桌面授权"
	}
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	body := "<!doctype html><html lang='zh-CN'><head><meta charset='utf-8'><title>" + html.EscapeString(title) +
		"</title><style>body{margin:0;min-height:100vh;display:grid;place-items:center;background:#f7f8fb;font-family:system-ui,-apple-system,sans-serif;color:#172033}" +
		".card{max-width:420px;padding:28px 30px;background:#fff;border:1px solid #e4e7ec;border-radius:16px;box-shadow:0 14px 36px rgba(24,33,51,.12)}" +
		".tag{display:inline-block;padding:4px 10px;border-radius:999px;font-size:12px;font-weight:600;color:" + accent + ";background:#f1f5f9;margin-bottom:14px}" +
		"h1{margin:0 0 10px;font-size:20px;line-height:1.3}p{margin:0;font-size:14px;line-height:1.65;color:#596579}</style></head><body>" +
		"<main class='card'><span class='tag'>" + html.EscapeString(badge) + "</span><h1>" + html.EscapeString(title) +
		"</h1><p>" + html.EscapeString(message) + "</p></main></body></html>"
	_, _ = w.Write([]byte(body))
}
