package account

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// Client 封装桌面端与云端 /api/auth/* 接口的 HTTP 往返。
type Client struct {
	HTTPClient *http.Client
}

type apiEnvelope struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

type authLoginData struct {
	Token    string   `json:"token"`
	UserInfo UserInfo `json:"userInfo"`
}

// NormalizeServerURL 校验并规范化云端根地址（如 https://labex.example.com）。
func NormalizeServerURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", &AuthError{
			StatusCode: http.StatusBadRequest,
			Code:       "invalid_request",
			Message:    "请输入服务端地址",
		}
	}
	if strings.ContainsAny(trimmed, "\r\n\x00") {
		return "", &AuthError{
			StatusCode: http.StatusBadRequest,
			Code:       "invalid_request",
			Message:    "服务端地址包含非法字符",
		}
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", &AuthError{
			StatusCode: http.StatusBadRequest,
			Code:       "invalid_request",
			Message:    "服务端地址必须是有效的 http 或 https 网址",
		}
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", &AuthError{
			StatusCode: http.StatusBadRequest,
			Code:       "invalid_request",
			Message:    "服务端地址不应包含查询参数或片段",
		}
	}
	return strings.TrimRight(parsed.String(), "/"), nil
}

// Login 调用 POST <serverURL>/api/auth/login。
func (c *Client) Login(ctx context.Context, serverURL string, in LoginInput) (Session, error) {
	base, err := NormalizeServerURL(serverURL)
	if err != nil {
		return Session{}, err
	}
	if strings.TrimSpace(in.Username) == "" || in.Password == "" {
		return Session{}, &AuthError{
			StatusCode: http.StatusBadRequest,
			Code:       "invalid_request",
			Message:    "用户名与密码都不能为空",
		}
	}
	payload := map[string]string{
		"username": strings.TrimSpace(in.Username),
		"password": in.Password,
	}
	if id := strings.TrimSpace(in.CaptchaID); id != "" {
		payload["captchaId"] = id
	}
	if code := strings.TrimSpace(in.CaptchaCode); code != "" {
		payload["captchaCode"] = code
	}
	return c.postAuth(ctx, base, "/api/auth/login", payload)
}

// Register 调用 POST <serverURL>/api/auth/register。
func (c *Client) Register(ctx context.Context, serverURL string, in RegisterInput) (Session, error) {
	base, err := NormalizeServerURL(serverURL)
	if err != nil {
		return Session{}, err
	}
	if strings.TrimSpace(in.Username) == "" || in.Password == "" {
		return Session{}, &AuthError{
			StatusCode: http.StatusBadRequest,
			Code:       "invalid_request",
			Message:    "用户名与密码都不能为空",
		}
	}
	payload := map[string]string{
		"username": strings.TrimSpace(in.Username),
		"password": in.Password,
	}
	if email := strings.TrimSpace(in.Email); email != "" {
		payload["email"] = email
	}
	if displayName := strings.TrimSpace(in.DisplayName); displayName != "" {
		payload["displayName"] = displayName
	}
	if id := strings.TrimSpace(in.CaptchaID); id != "" {
		payload["captchaId"] = id
	}
	if code := strings.TrimSpace(in.CaptchaCode); code != "" {
		payload["captchaCode"] = code
	}
	endpoint := "/api/auth/register"
	if invite := strings.TrimSpace(in.InviteCode); invite != "" {
		payload["inviteCode"] = invite
		endpoint = "/api/auth/invite-register"
	}
	return c.postAuth(ctx, base, endpoint, payload)
}

// AuthConfig 调用 GET <serverURL>/api/auth/config 读取邀请码与第三方登录能力配置。
func (c *Client) AuthConfig(ctx context.Context, serverURL string) (AuthConfig, error) {
	base, err := NormalizeServerURL(serverURL)
	if err != nil {
		return AuthConfig{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/auth/config", nil)
	if err != nil {
		return AuthConfig{}, &AuthError{
			StatusCode: http.StatusServiceUnavailable,
			Code:       "account_server_unavailable",
			Message:    "构造认证配置请求失败",
			cause:      ErrServerUnavailable,
		}
	}
	status, env, err := c.doJSON(req)
	if err != nil {
		return AuthConfig{}, err
	}
	if err := mapEnvelopeError(status, env, false); err != nil {
		return AuthConfig{}, err
	}
	var raw struct {
		InviteCodeEnabled     bool `json:"inviteCodeEnabled"`
		DesktopOAuthSupported bool `json:"desktopOAuthSupported"`
		OAuthProviders        struct {
			Providers []string `json:"providers"`
		} `json:"oauthProviders"`
	}
	if err := json.Unmarshal(env.Data, &raw); err != nil {
		return AuthConfig{}, &AuthError{
			StatusCode: http.StatusBadGateway,
			Code:       "account_server_unavailable",
			Message:    "无法解析云端认证配置",
			cause:      ErrServerUnavailable,
		}
	}
	providers := make([]string, 0, len(raw.OAuthProviders.Providers))
	seen := map[string]bool{}
	for _, p := range raw.OAuthProviders.Providers {
		name := strings.ToLower(strings.TrimSpace(p))
		if name != "" && !seen[name] {
			seen[name] = true
			providers = append(providers, name)
		}
	}
	return AuthConfig{
		InviteCodeEnabled:     raw.InviteCodeEnabled,
		OAuthProviders:        providers,
		DesktopOAuthSupported: raw.DesktopOAuthSupported,
	}, nil
}

// ExchangeOAuthCode 用桌面回调收到的一次性 oauthCode 调 POST <serverURL>/api/auth/login 换取会话令牌。
func (c *Client) ExchangeOAuthCode(ctx context.Context, serverURL, oauthCode string) (Session, error) {
	base, err := NormalizeServerURL(serverURL)
	if err != nil {
		return Session{}, err
	}
	code := strings.TrimSpace(oauthCode)
	if code == "" {
		return Session{}, &AuthError{
			StatusCode: http.StatusBadRequest,
			Code:       "account_oauth_code_invalid",
			Message:    "第三方授权凭证为空，请重试",
		}
	}
	return c.postAuth(ctx, base, "/api/auth/login", map[string]string{
		"oauthCode": code,
	})
}

// Captcha 调用 GET <serverURL>/api/auth/captcha?scene=<scene> 获取图形验证码。
func (c *Client) Captcha(ctx context.Context, serverURL, scene string) (CaptchaChallenge, error) {
	base, err := NormalizeServerURL(serverURL)
	if err != nil {
		return CaptchaChallenge{}, err
	}
	if scene != "register" {
		scene = "login"
	}
	endpoint := base + "/api/auth/captcha?scene=" + url.QueryEscape(scene)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return CaptchaChallenge{}, &AuthError{
			StatusCode: http.StatusServiceUnavailable,
			Code:       "account_server_unavailable",
			Message:    "构造验证码请求失败",
			cause:      ErrServerUnavailable,
		}
	}
	status, env, err := c.doJSON(req)
	if err != nil {
		return CaptchaChallenge{}, err
	}
	if err := mapEnvelopeError(status, env, false); err != nil {
		return CaptchaChallenge{}, err
	}
	var out CaptchaChallenge
	if err := json.Unmarshal(env.Data, &out); err != nil || out.CaptchaID == "" || out.ImageDataURL == "" {
		return CaptchaChallenge{}, &AuthError{
			StatusCode: http.StatusBadGateway,
			Code:       "account_server_unavailable",
			Message:    "服务端返回的验证码数据格式无效",
			cause:      ErrServerUnavailable,
		}
	}
	return out, nil
}

// Verify 调用 GET <serverURL>/api/auth/userinfo 校验既有 JWT 是否仍有效。
func (c *Client) Verify(ctx context.Context, sess Session) (UserInfo, error) {
	base, err := NormalizeServerURL(sess.ServerURL)
	if err != nil {
		return UserInfo{}, err
	}
	if strings.TrimSpace(sess.Token) == "" {
		return UserInfo{}, ErrNotLoggedIn
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/auth/userinfo", nil)
	if err != nil {
		return UserInfo{}, &AuthError{
			StatusCode: http.StatusServiceUnavailable,
			Code:       "account_server_unavailable",
			Message:    "无法验证登录状态",
			cause:      ErrServerUnavailable,
		}
	}
	req.Header.Set("Authorization", "Bearer "+sess.Token)

	status, env, err := c.doJSON(req)
	if err != nil {
		return UserInfo{}, err
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return UserInfo{}, &AuthError{
			StatusCode: http.StatusBadRequest,
			Code:       "account_session_expired",
			Message:    "登录已失效，请重新登录",
			cause:      ErrSessionExpired,
		}
	}
	if err := mapEnvelopeError(status, env, true); err != nil {
		return UserInfo{}, err
	}
	var info UserInfo
	if len(env.Data) > 0 {
		if err := json.Unmarshal(env.Data, &info); err != nil {
			return UserInfo{}, &AuthError{
				StatusCode: http.StatusBadGateway,
				Code:       "account_server_unavailable",
				Message:    "无法解析云端用户信息",
				cause:      ErrServerUnavailable,
			}
		}
	}
	return info, nil
}

func (c *Client) postAuth(ctx context.Context, base, path string, payload map[string]string) (Session, error) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return Session{}, fmt.Errorf("encode auth payload: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+path, bytes.NewReader(encoded))
	if err != nil {
		return Session{}, &AuthError{
			StatusCode: http.StatusServiceUnavailable,
			Code:       "account_server_unavailable",
			Message:    "构造登录请求失败",
			cause:      ErrServerUnavailable,
		}
	}
	req.Header.Set("Content-Type", "application/json")
	status, env, err := c.doJSON(req)
	if err != nil {
		return Session{}, err
	}
	if err := mapEnvelopeError(status, env, false); err != nil {
		return Session{}, err
	}
	var data authLoginData
	if err := json.Unmarshal(env.Data, &data); err != nil || strings.TrimSpace(data.Token) == "" {
		return Session{}, &AuthError{
			StatusCode: http.StatusBadGateway,
			Code:       "account_server_unavailable",
			Message:    "云端认证响应缺少有效令牌",
			cause:      ErrServerUnavailable,
		}
	}
	username := data.UserInfo.Username
	if username == "" {
		username = payload["username"]
	}
	return Session{
		Token:       data.Token,
		ServerURL:   base,
		UserID:      data.UserInfo.UserID,
		Username:    username,
		DisplayName: data.UserInfo.DisplayName,
	}, nil
}

func (c *Client) doJSON(req *http.Request) (int, apiEnvelope, error) {
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return 0, apiEnvelope{}, &AuthError{
			StatusCode: http.StatusServiceUnavailable,
			Code:       "account_server_unavailable",
			Message:    "无法连接云端认证服务，请确认服务器地址与网络",
			cause:      ErrServerUnavailable,
		}
	}
	defer resp.Body.Close()

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxAuthResponseBytes))
	if readErr != nil {
		return resp.StatusCode, apiEnvelope{}, &AuthError{
			StatusCode: http.StatusBadGateway,
			Code:       "account_server_unavailable",
			Message:    "读取云端认证响应失败",
			cause:      ErrServerUnavailable,
		}
	}
	var env apiEnvelope
	if len(bytes.TrimSpace(body)) > 0 {
		if err := json.Unmarshal(body, &env); err != nil {
			if resp.StatusCode >= 500 || resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
				return resp.StatusCode, apiEnvelope{}, nil
			}
			return resp.StatusCode, apiEnvelope{}, &AuthError{
				StatusCode: http.StatusBadGateway,
				Code:       "account_server_unavailable",
				Message:    "云端返回了无法识别的响应格式",
				cause:      ErrServerUnavailable,
			}
		}
	}
	return resp.StatusCode, env, nil
}

func (c *Client) httpClient() *http.Client {
	if c != nil && c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: DefaultHTTPTimeout}
}
