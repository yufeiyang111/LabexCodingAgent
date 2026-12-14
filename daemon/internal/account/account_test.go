package account

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
)

type memorySecretBackend struct {
	mu      sync.Mutex
	entries map[string]string
}

func newMemorySecretBackend() *memorySecretBackend {
	return &memorySecretBackend{entries: map[string]string{}}
}

func (m *memorySecretBackend) key(service, account string) string {
	return service + "\x00" + account
}

func (m *memorySecretBackend) Get(service, account string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	val, ok := m.entries[m.key(service, account)]
	if !ok {
		return "", device.ErrSecretNotFound
	}
	return val, nil
}

func (m *memorySecretBackend) Set(service, account, secret string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.entries[m.key(service, account)] = secret
	return nil
}

func (m *memorySecretBackend) Delete(service, account string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := m.key(service, account)
	if _, ok := m.entries[k]; !ok {
		return device.ErrSecretNotFound
	}
	delete(m.entries, k)
	return nil
}

func (m *memorySecretBackend) Probe(string, string) error { return nil }

func (m *memorySecretBackend) Location(service, account string) string {
	return fmt.Sprintf("memory (%s:%s)", service, account)
}

func makeFakeJWT(exp int64) string {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS512"}`))
	payload := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"sub":"7","exp":%d}`, exp)))
	return header + "." + payload + ".sig"
}

func TestStoreSaveLoadRoundTripAndTokenRedaction(t *testing.T) {
	backend := newMemorySecretBackend()
	dir := t.TempDir()
	const secretJWT = "header.payload.very-secret-token-xyz"
	store := &Store{Backend: backend, StateDir: dir}

	sess := Session{
		Token:       secretJWT,
		ServerURL:   "https://labex.example.com/",
		UserID:      42,
		Username:    "alice",
		DisplayName: "Alice Lin",
	}
	if err := store.Save(sess); err != nil {
		t.Fatalf("Save: %v", err)
	}
	// 确认使用独立条目 user-session 且同一服务名 LabexAgent
	if _, err := backend.Get(DefaultServiceName, DefaultAccountEntry); err != nil {
		t.Fatalf("expected user-session entry in backend: %v", err)
	}
	// 日志格式化与状态投影绝不能暴露 token
	if strings.Contains(sess.String(), secretJWT) || strings.Contains(sess.GoString(), secretJWT) {
		t.Fatalf("Session formatting leaked token")
	}

	reloaded := &Store{Backend: backend, StateDir: dir}
	got, err := reloaded.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.ServerURL != "https://labex.example.com" || got.Username != "alice" || got.Token != secretJWT {
		t.Fatalf("unexpected reloaded session: %#v", got)
	}

	if err := store.Clear(); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	if _, err := reloaded.Load(); !errors.Is(err, ErrNotLoggedIn) {
		t.Fatalf("expected ErrNotLoggedIn after Clear, got %v", err)
	}
}

func TestLoginCaptchaAndRegisterFlow(t *testing.T) {
	exp := time.Now().Add(24 * time.Hour).Unix()
	jwt := makeFakeJWT(exp)

	var lastReqPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastReqPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/auth/login":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["captchaCode"] == "" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code":    backendCodeCaptchaRequired,
					"message": "请先完成图形验证码",
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"token": jwt,
					"userInfo": map[string]any{
						"userId":      19,
						"username":    body["username"],
						"displayName": "张同学",
					},
				},
			})
		case "/api/auth/captcha":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"captchaId":        "cap-1",
					"image":            "data:image/png;base64,iVBORw0KGgo=",
					"expiresInSeconds": 120,
				},
			})
		case "/api/auth/register":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"token": jwt,
					"userInfo": map[string]any{
						"userId":      20,
						"username":    "bob",
						"displayName": "",
					},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	svc := NewService(&Store{Backend: newMemorySecretBackend(), StateDir: t.TempDir()}, nil)
	ctx := context.Background()

	// 1. 触发需要验证码（422）
	_, err := svc.Login(ctx, srv.URL, LoginInput{Username: "alice", Password: "secret"})
	var authErr *AuthError
	if !errors.As(err, &authErr) || authErr.StatusCode != http.StatusUnprocessableEntity || !authErr.CaptchaRequired {
		t.Fatalf("expected 422 CaptchaRequired error, got %v", err)
	}

	// 2. 拉验证码后重登成功
	ch, err := svc.Captcha(ctx, srv.URL, "login")
	if err != nil || ch.CaptchaID != "cap-1" {
		t.Fatalf("Captcha failed: %v %+v", err, ch)
	}
	st, err := svc.Login(ctx, srv.URL, LoginInput{
		Username:    "alice",
		Password:    "secret",
		CaptchaID:   "cap-1",
		CaptchaCode: "AB12",
	})
	if err != nil {
		t.Fatalf("Login with captcha failed: %v", err)
	}
	if !st.LoggedIn || st.Username != "alice" || st.DisplayName != "张同学" || st.ExpiresAt == "" {
		t.Fatalf("unexpected state after login: %+v", st)
	}
	rawJSON, _ := json.Marshal(st)
	if strings.Contains(string(rawJSON), jwt) {
		t.Fatalf("state JSON leaked token: %s", string(rawJSON))
	}

	// 3. Logout 只清本地，不请求服务端
	lastReqPath = ""
	outState, err := svc.Logout()
	if err != nil || outState.LoggedIn {
		t.Fatalf("Logout failed: err=%v state=%+v", err, outState)
	}
	if lastReqPath != "" {
		t.Fatalf("Logout must not call backend revocation endpoint, called %q", lastReqPath)
	}

	// 4. Register 成功且缺失字段 displayName 用空串
	regState, err := svc.Register(ctx, srv.URL, RegisterInput{Username: "bob", Password: "password123"})
	if err != nil || !regState.LoggedIn || regState.DisplayName != "" || regState.UserID != 20 {
		t.Fatalf("Register unexpected: err=%v state=%+v", err, regState)
	}
}

func TestVerifyClearsSessionOn401AndKeepsOnServerError(t *testing.T) {
	jwt := makeFakeJWT(time.Now().Add(time.Hour).Unix())
	statusCode := http.StatusOK
	bodyCode := 0

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(statusCode)
		if statusCode == http.StatusOK {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": bodyCode,
				"data": map[string]any{
					"userId":      8,
					"username":    "alice",
					"displayName": "Alice",
				},
			})
		}
	}))
	defer srv.Close()

	backend := newMemorySecretBackend()
	store := &Store{Backend: backend, StateDir: t.TempDir()}
	if err := store.Save(Session{Token: jwt, ServerURL: srv.URL, UserID: 8, Username: "alice"}); err != nil {
		t.Fatalf("Save: %v", err)
	}

	svc := NewService(store, nil)
	// 1. 正常校验通过
	st, err := svc.Verify(context.Background())
	if err != nil || !st.LoggedIn || st.LastVerifyError != "" {
		t.Fatalf("expected loggedIn, got state=%+v err=%v", st, err)
	}

	// 2. 服务端 503 暂不可用：保持未登录+说明原因，但不清空凭据库
	statusCode = http.StatusServiceUnavailable
	st, err = svc.Verify(context.Background())
	if !errors.Is(err, ErrServerUnavailable) || st.LoggedIn || st.LastVerifyError == "" {
		t.Fatalf("expected ErrServerUnavailable with reason, got state=%+v err=%v", st, err)
	}
	if _, loadErr := store.Load(); loadErr != nil {
		t.Fatalf("expected stored session kept on transient 503, got %v", loadErr)
	}

	// 3. 收到 HTTP 200 且业务码 -1001（Spring Security /auth/** permitAll 场景下的失效）同样清除凭据
	statusCode = http.StatusOK
	bodyCode = backendCodeInvalidCredentials
	st, err = svc.Verify(context.Background())
	if !errors.Is(err, ErrSessionExpired) || st.LoggedIn || st.LastVerifyError == "" {
		t.Fatalf("expected ErrSessionExpired on -1001, got state=%+v err=%v", st, err)
	}
	if _, loadErr := store.Load(); !errors.Is(loadErr, ErrNotLoggedIn) {
		t.Fatalf("expected credential cleared after -1001, got %v", loadErr)
	}

	// 4. 再存一次，测试 HTTP 401：同样清除本机凭据库并保持未登录+说明原因
	if err := store.Save(Session{Token: jwt, ServerURL: srv.URL, UserID: 8, Username: "alice"}); err != nil {
		t.Fatalf("re-Save: %v", err)
	}
	statusCode = http.StatusUnauthorized
	st, err = svc.Verify(context.Background())
	if !errors.Is(err, ErrSessionExpired) || st.LoggedIn || st.LastVerifyError == "" {
		t.Fatalf("expected ErrSessionExpired, got state=%+v err=%v", st, err)
	}
	if _, loadErr := store.Load(); !errors.Is(loadErr, ErrNotLoggedIn) {
		t.Fatalf("expected credential cleared after 401, got %v", loadErr)
	}
}

func TestAuthConfigInviteRegisterAndCompleteOAuth(t *testing.T) {
	jwt := makeFakeJWT(time.Now().Add(2 * time.Hour).Unix())
	var calledPath string
	var lastBody map[string]string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calledPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/auth/config" && r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"inviteCodeEnabled":     true,
					"desktopOAuthSupported": true,
					"oauthProviders":        map[string]any{"providers": []string{"GitHub", "google", "github"}},
				},
			})
			return
		}
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		lastBody = body
		if r.URL.Path == "/api/auth/invite-register" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"token":    jwt,
					"userInfo": map[string]any{"userId": 55, "username": body["username"], "displayName": "Invited"},
				},
			})
			return
		}
		if r.URL.Path == "/api/auth/login" && body["oauthCode"] == "unbound-code" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code":    backendCodeOAuthAccountNotBound,
				"message": "该第三方账号尚未绑定本地账号",
			})
			return
		}
		if r.URL.Path == "/api/auth/login" && body["oauthCode"] == "valid-oauth-code" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"token":    jwt,
					"userInfo": map[string]any{"userId": 88, "username": "gh_user", "displayName": "GH User"},
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	store := &Store{Backend: newMemorySecretBackend(), StateDir: t.TempDir()}
	svc := NewService(store, nil)
	ctx := context.Background()

	// 1. AuthConfig 正确解析与去重小写化
	cfg, err := svc.AuthConfig(ctx, srv.URL)
	if err != nil {
		t.Fatalf("AuthConfig: %v", err)
	}
	if !cfg.InviteCodeEnabled || !cfg.DesktopOAuthSupported || len(cfg.OAuthProviders) != 2 || cfg.OAuthProviders[0] != "github" {
		t.Fatalf("unexpected AuthConfig: %+v", cfg)
	}

	// 2. 带 inviteCode 注册自动路由到 /api/auth/invite-register
	regSt, err := svc.Register(ctx, srv.URL, RegisterInput{
		Username:   "invited_u",
		Password:   "password123",
		InviteCode: "LABEX-2026",
	})
	if err != nil || !regSt.LoggedIn || calledPath != "/api/auth/invite-register" || lastBody["inviteCode"] != "LABEX-2026" {
		t.Fatalf("invite register mismatch: path=%q body=%v state=%+v err=%v", calledPath, lastBody, regSt, err)
	}

	// 3. CompleteOAuth 未绑定返回 account_oauth_not_bound 且不覆盖凭据库
	_, err = svc.CompleteOAuth(ctx, srv.URL, "unbound-code")
	var authErr *AuthError
	if !errors.As(err, &authErr) || authErr.Code != "account_oauth_not_bound" {
		t.Fatalf("expected account_oauth_not_bound, got %v", err)
	}

	// 4. CompleteOAuth 成功写入凭据库且 state JSON 不含 token
	oauthSt, err := svc.CompleteOAuth(ctx, srv.URL, "valid-oauth-code")
	if err != nil || !oauthSt.LoggedIn || oauthSt.Username != "gh_user" || oauthSt.UserID != 88 {
		t.Fatalf("CompleteOAuth failed: state=%+v err=%v", oauthSt, err)
	}
	raw, _ := json.Marshal(oauthSt)
	if strings.Contains(string(raw), jwt) {
		t.Fatalf("CompleteOAuth state leaked JWT: %s", string(raw))
	}
}
