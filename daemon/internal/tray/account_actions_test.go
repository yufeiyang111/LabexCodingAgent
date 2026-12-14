package tray

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/account"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
)

type fakeAccountBackend struct {
	mu      sync.Mutex
	entries map[string]string
}

func (f *fakeAccountBackend) key(service, acc string) string { return service + "\x00" + acc }

func (f *fakeAccountBackend) Get(service, acc string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.entries[f.key(service, acc)]
	if !ok {
		return "", device.ErrSecretNotFound
	}
	return v, nil
}

func (f *fakeAccountBackend) Set(service, acc, secret string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.entries[f.key(service, acc)] = secret
	return nil
}

func (f *fakeAccountBackend) Delete(service, acc string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := f.key(service, acc)
	if _, ok := f.entries[k]; !ok {
		return device.ErrSecretNotFound
	}
	delete(f.entries, k)
	return nil
}

func (f *fakeAccountBackend) Probe(string, string) error        { return nil }
func (f *fakeAccountBackend) Location(s, a string) string     { return s + ":" + a }

// 1x1 透明 PNG
const samplePNGDataURL = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="

func startAccountTestUIServer(t *testing.T, svc *account.Service) (*UIServer, string) {
	t.Helper()
	sessions := NewUISessionManager(UISessionConfig{})
	grant, err := sessions.IssueBootstrap("host-acc", CapabilitySettings)
	if err != nil {
		t.Fatalf("IssueBootstrap: %v", err)
	}
	secret, _, err := sessions.ExchangeBootstrap(grant.BootstrapToken)
	if err != nil {
		t.Fatalf("ExchangeBootstrap: %v", err)
	}

	mapErr := func(err error) *ActionError {
		var authErr *account.AuthError
		if errors.As(err, &authErr) {
			st := authErr.StatusCode
			if st == 0 || st == http.StatusUnauthorized {
				st = http.StatusBadRequest
			}
			return &ActionError{StatusCode: st, Code: authErr.Code, Message: authErr.Message}
		}
		return &ActionError{StatusCode: http.StatusInternalServerError, Code: "account_failed", Message: "账号操作失败"}
	}
	toResult := func(st account.State) AccountStateResult {
		return AccountStateResult{
			LoggedIn:        st.LoggedIn,
			UserID:          st.UserID,
			Username:        st.Username,
			DisplayName:     st.DisplayName,
			ServerURL:       st.ServerURL,
			ExpiresAt:       st.ExpiresAt,
			LastVerifyError: st.LastVerifyError,
		}
	}

	srv, err := StartUIServerWithOptions(NewStateHub(AuthoritativeSources{}), UIServerOptions{
		Sessions: sessions,
		Account: &AccountHandlers{
			State: func(ctx context.Context) (AccountStateResult, *ActionError) {
				st, _ := svc.EnsureVerified(ctx)
				return toResult(st), nil
			},
			Login: func(ctx context.Context, req AccountLoginRequest) (AccountStateResult, *ActionError) {
				st, err := svc.Login(ctx, req.ServerURL, account.LoginInput{
					Username: req.Username, Password: req.Password,
					CaptchaID: req.CaptchaID, CaptchaCode: req.CaptchaCode,
				})
				if err != nil {
					return AccountStateResult{}, mapErr(err)
				}
				return toResult(st), nil
			},
			Register: func(ctx context.Context, req AccountRegisterRequest) (AccountStateResult, *ActionError) {
				st, err := svc.Register(ctx, req.ServerURL, account.RegisterInput{
					Username: req.Username, Email: req.Email, DisplayName: req.DisplayName,
					Password: req.Password, CaptchaID: req.CaptchaID, CaptchaCode: req.CaptchaCode,
				})
				if err != nil {
					return AccountStateResult{}, mapErr(err)
				}
				return toResult(st), nil
			},
			Logout: func(context.Context) (AccountStateResult, *ActionError) {
				st, err := svc.Logout()
				if err != nil {
					return AccountStateResult{}, mapErr(err)
				}
				return toResult(st), nil
			},
			Captcha: func(ctx context.Context, req AccountCaptchaRequest) (AccountCaptchaChallenge, *ActionError) {
				ch, err := svc.Captcha(ctx, req.ServerURL, req.Scene)
				if err != nil {
					return AccountCaptchaChallenge{}, mapErr(err)
				}
				return AccountCaptchaChallenge{
					CaptchaID: ch.CaptchaID, ImageDataURL: ch.ImageDataURL, ExpiresInSeconds: ch.ExpiresInSeconds,
				}, nil
			},
		},
	})
	if err != nil {
		t.Fatalf("StartUIServerWithOptions: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})
	return srv, secret
}

func doUIRequest(t *testing.T, srv *UIServer, secret, method, path string, body any) (int, string, http.Header) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		encoded, _ := json.Marshal(body)
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequest(method, strings.TrimRight(srv.URL(), "/")+path, reader)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	origin := strings.TrimRight(srv.URL(), "/")
	if method == http.MethodPost {
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
	}
	if secret != "" {
		req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: secret})
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw), resp.Header
}

func TestUIServerAccountFlowRedactsTokenAndHandlesCaptchaAnd401(t *testing.T) {
	const secretJWT = "eyJhbGciOiJIUzUxMiJ9.eyJleHAiOjE5OTk5OTk5OTl9.TOP_SECRET_SIGNATURE"
	const secretPassword = "super-secret-password-999"
	userInfoStatus := http.StatusOK

	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/auth/login":
			var in map[string]string
			_ = json.NewDecoder(r.Body).Decode(&in)
			if in["password"] != secretPassword {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": -1001, "message": "用户名或密码错误"})
				return
			}
			if in["captchaCode"] == "" {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": -1002, "message": "需要图形验证码"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"token": secretJWT,
					"userInfo": map[string]any{
						"userId":      7,
						"username":    in["username"],
						"displayName": "实验室同学",
					},
				},
			})
		case "/api/auth/captcha":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"captchaId":        "cap-ui-1",
					"image":            samplePNGDataURL,
					"expiresInSeconds": 120,
				},
			})
		case "/api/auth/register":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"token": secretJWT,
					"userInfo": map[string]any{
						"userId":   12,
						"username": "newbie",
					},
				},
			})
		case "/api/auth/userinfo":
			w.WriteHeader(userInfoStatus)
			if userInfoStatus == http.StatusOK {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0,
					"data": map[string]any{"userId": 7, "username": "alice", "displayName": "实验室同学"},
				})
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer cloud.Close()

	backend := &fakeAccountBackend{entries: map[string]string{}}
	stateDir := t.TempDir()
	store := &account.Store{Backend: backend, StateDir: stateDir}
	svc := account.NewService(store, nil)
	srv, secret := startAccountTestUIServer(t, svc)

	// 缺本地会话 cookie 时被拒绝
	code, _, _ := doUIRequest(t, srv, "", http.MethodGet, "/api/account/state", nil)
	if code != http.StatusUnauthorized {
		t.Fatalf("missing cookie got %d, want 401", code)
	}

	// 无 settings 权限时返回 403 insufficient_capability
	syncGrant, _ := srv.Sessions().IssueBootstrap("host-no-settings", CapabilitySync)
	syncSecret, _, _ := srv.Sessions().ExchangeBootstrap(syncGrant.BootstrapToken)
	code, _, _ = doUIRequest(t, srv, syncSecret, http.MethodGet, "/api/account/state", nil)
	if code != http.StatusForbidden {
		t.Fatalf("insufficient capability got %d, want 403", code)
	}

	// 未登录初始状态
	code, body, _ := doUIRequest(t, srv, secret, http.MethodGet, "/api/account/state", nil)
	if code != http.StatusOK || !strings.Contains(body, `"loggedIn":false`) {
		t.Fatalf("initial state unexpected: %d %s", code, body)
	}

	// 密码错误：不得返回 HTTP 401（避免被本地会话误当作 session_revoked）
	code, body, _ = doUIRequest(t, srv, secret, http.MethodPost, "/api/account/login", map[string]string{
		"serverUrl": cloud.URL, "username": "alice", "password": "wrong",
	})
	if code != http.StatusBadRequest || strings.Contains(body, "wrong") {
		t.Fatalf("wrong password unexpected: %d %s", code, body)
	}

	// 需要验证码：返回 422
	code, body, _ = doUIRequest(t, srv, secret, http.MethodPost, "/api/account/login", map[string]string{
		"serverUrl": cloud.URL, "username": "alice", "password": secretPassword,
	})
	if code != http.StatusUnprocessableEntity {
		t.Fatalf("captcha required got %d %s, want 422", code, body)
	}

	// 获取同源验证码与 PNG 图片
	code, body, _ = doUIRequest(t, srv, secret, http.MethodGet, fmt.Sprintf("/api/account/captcha?scene=login&serverUrl=%s", cloud.URL), nil)
	if code != http.StatusOK || !strings.Contains(body, "/api/account/captcha/image?id=cap-ui-1") {
		t.Fatalf("captcha fetch unexpected: %d %s", code, body)
	}
	var capRes AccountCaptchaResult
	_ = json.Unmarshal([]byte(body), &capRes)
	code, imgBody, hdr := doUIRequest(t, srv, secret, http.MethodGet, capRes.ImageURL, nil)
	if code != http.StatusOK || hdr.Get("Content-Type") != "image/png" || len(imgBody) == 0 {
		t.Fatalf("captcha image unexpected: %d ct=%q", code, hdr.Get("Content-Type"))
	}

	// 带验证码登录成功：检查响应体绝不含 token 与密码，且写入系统凭据库
	code, body, _ = doUIRequest(t, srv, secret, http.MethodPost, "/api/account/login", map[string]string{
		"serverUrl": cloud.URL, "username": "alice", "password": secretPassword,
		"captchaId": "cap-ui-1", "captchaCode": "1234",
	})
	if code != http.StatusOK || !strings.Contains(body, `"loggedIn":true`) || !strings.Contains(body, `"alice"`) {
		t.Fatalf("login failed: %d %s", code, body)
	}
	for _, secretStr := range []string{secretJWT, secretPassword, "TOP_SECRET_SIGNATURE"} {
		if strings.Contains(body, secretStr) {
			t.Fatalf("login response leaked secret %q: %s", secretStr, body)
		}
	}

	// 模拟进程重启后新建 account.Service 并触发启动校验（云端返回 401 -> 清凭据并返回未登录）
	userInfoStatus = http.StatusUnauthorized
	restartedSvc := account.NewService(&account.Store{Backend: backend, StateDir: stateDir}, nil)
	restartedSrv, restartedSecret := startAccountTestUIServer(t, restartedSvc)
	code, body, _ = doUIRequest(t, restartedSrv, restartedSecret, http.MethodGet, "/api/account/state", nil)
	if code != http.StatusOK || !strings.Contains(body, `"loggedIn":false`) || strings.Contains(body, secretJWT) {
		t.Fatalf("expired verify state unexpected: %d %s", code, body)
	}
	if _, err := (&account.Store{Backend: backend, StateDir: stateDir}).Load(); !errors.Is(err, account.ErrNotLoggedIn) {
		t.Fatalf("expected stored token cleared after 401, got %v", err)
	}

	// 注册 + 登出
	code, body, _ = doUIRequest(t, restartedSrv, restartedSecret, http.MethodPost, "/api/account/register", map[string]string{
		"serverUrl": cloud.URL, "username": "newbie", "password": secretPassword,
	})
	if code != http.StatusOK || !strings.Contains(body, `"newbie"`) || strings.Contains(body, secretJWT) {
		t.Fatalf("register unexpected: %d %s", code, body)
	}
	code, body, _ = doUIRequest(t, restartedSrv, restartedSecret, http.MethodPost, "/api/account/logout", map[string]any{})
	if code != http.StatusOK || !strings.Contains(body, `"loggedIn":false`) || strings.Contains(body, secretJWT) {
		t.Fatalf("logout unexpected: %d %s", code, body)
	}
}
