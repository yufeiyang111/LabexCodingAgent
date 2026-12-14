package tray

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func startOAuthTestServer(t *testing.T, desktopSupported bool, onOpen func(string)) (*UIServer, string, *http.Cookie, *http.Cookie, *int) {
	t.Helper()
	sessions := NewUISessionManager(UISessionConfig{BootstrapTTL: 30 * time.Second, SessionTTL: time.Hour})
	hub := NewStateHub(AuthoritativeSources{StateDir: t.TempDir()})
	exchangeCalls := 0

	srv, err := StartUIServerWithOptions(hub, UIServerOptions{
		Sessions: sessions,
		OpenURL: func(raw string) error {
			if onOpen != nil {
				onOpen(raw)
			}
			return nil
		},
		Account: &AccountHandlers{
			ResolveServer: func(raw string) string {
				if strings.TrimSpace(raw) != "" {
					return strings.TrimSpace(raw)
				}
				return "https://labex.example.com"
			},
			AuthConfig: func(context.Context, string) (AccountAuthConfig, *ActionError) {
				return AccountAuthConfig{
					InviteCodeEnabled:     true,
					OAuthProviders:        []string{"github", "google"},
					DesktopOAuthSupported: desktopSupported,
				}, nil
			},
			CompleteOAuth: func(_ context.Context, serverURL, oauthCode string) (AccountStateResult, *ActionError) {
				exchangeCalls++
				if oauthCode == "bad-code" {
					return AccountStateResult{}, &ActionError{StatusCode: http.StatusConflict, Code: "account_oauth_not_bound", Message: "尚未绑定本地账号"}
				}
				return AccountStateResult{
					LoggedIn:         true,
					UserID:           99,
					Username:         "oauth_alice",
					DisplayName:      "OAuth Alice",
					ServerURL:        serverURL,
					DefaultServerURL: "https://labex.example.com",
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
	origin := strings.TrimSuffix(srv.URL(), "/")
	roGrant, _ := sessions.IssueBootstrap("ro", CapabilityWorkspaceRead)
	setGrant, _ := sessions.IssueBootstrap("set", CapabilitySettings)
	return srv, origin, exchangeSessionViaHTTP(t, srv.URL(), origin, roGrant.BootstrapToken), exchangeSessionViaHTTP(t, srv.URL(), origin, setGrant.BootstrapToken), &exchangeCalls
}

func TestAccountConfigAndOAuthUnsupportedRejected(t *testing.T) {
	var opened string
	srv, origin, noCapCookie, capCookie, _ := startOAuthTestServer(t, false, func(raw string) { opened = raw })
	client := &http.Client{Timeout: 5 * time.Second}

	// 1. 缺 settings 权限被拒
	reqCfgNoCap, _ := http.NewRequest(http.MethodGet, srv.URL()+"api/account/config", nil)
	reqCfgNoCap.AddCookie(noCapCookie)
	resp, err := client.Do(reqCfgNoCap)
	if err != nil {
		t.Fatalf("GET config noCap: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("缺少 settings 权限必须 403，实际 %d", resp.StatusCode)
	}

	// 2. 正常读取配置
	reqCfg, _ := http.NewRequest(http.MethodGet, srv.URL()+"api/account/config", nil)
	reqCfg.AddCookie(capCookie)
	resp, _ = client.Do(reqCfg)
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"inviteCodeEnabled":true`) {
		t.Fatalf("unexpected config response: %d %s", resp.StatusCode, body)
	}

	// 3. 后端不支持 desktop OAuth 时，/oauth/start 明确返回 oauth_desktop_unsupported 且不拉起浏览器
	reqStart, _ := http.NewRequest(http.MethodPost, srv.URL()+"api/account/oauth/start", bytes.NewReader([]byte(`{"provider":"github"}`)))
	reqStart.Header.Set("Origin", origin)
	reqStart.Header.Set("Content-Type", "application/json")
	reqStart.AddCookie(capCookie)
	resp, _ = client.Do(reqStart)
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "oauth_desktop_unsupported") || opened != "" {
		t.Fatalf("expected oauth_desktop_unsupported without launching browser, got %d %s opened=%q", resp.StatusCode, body, opened)
	}
}

func TestAccountOAuthLoopbackFlowCallbackAndSecurityBoundary(t *testing.T) {
	var openedURL string
	srv, origin, _, capCookie, exchangeCalls := startOAuthTestServer(t, true, func(raw string) { openedURL = raw })
	client := &http.Client{Timeout: 5 * time.Second}

	// 1. 校验非回调接口依然禁止 cross-site Sec-Fetch-Site
	reqCross, _ := http.NewRequest(http.MethodGet, srv.URL()+"api/status", nil)
	reqCross.Header.Set("Sec-Fetch-Site", "cross-site")
	resp, _ := client.Do(reqCross)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("/api/status 必须继续拒绝 cross-site，实际 %d", resp.StatusCode)
	}

	// 2. 启动 OAuth 流程并核对拉起浏览器携带受保护 loopback 回调地址与 state
	reqStart, _ := http.NewRequest(http.MethodPost, srv.URL()+"api/account/oauth/start", bytes.NewReader([]byte(`{"provider":"github"}`)))
	reqStart.Header.Set("Origin", origin)
	reqStart.Header.Set("Content-Type", "application/json")
	reqStart.AddCookie(capCookie)
	resp, _ = client.Do(reqStart)
	startBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /oauth/start failed: %d %s", resp.StatusCode, startBody)
	}
	var started AccountOAuthStartResult
	_ = json.Unmarshal(startBody, &started)
	if started.AttemptID == "" || started.Status != "pending" {
		t.Fatalf("unexpected start result: %+v", started)
	}

	parsedOpen, err := url.Parse(openedURL)
	if err != nil {
		t.Fatalf("invalid openedURL %q: %v", openedURL, err)
	}
	q := parsedOpen.Query()
	desktopState := q.Get("desktop_state")
	desktopCallback := q.Get("desktop_callback")
	if !strings.HasPrefix(desktopCallback, origin+"/api/account/oauth/callback") || len(desktopState) < 16 {
		t.Fatalf("unexpected callback params: callback=%q state=%q", desktopCallback, desktopState)
	}

	// 3. 伪造/错误 desktop_state 访问回调页必须被拒且不得调 CompleteOAuth
	reqBadCB, _ := http.NewRequest(http.MethodGet, desktopCallback+"?oauth_code=good&desktop_state=forged-state", nil)
	reqBadCB.Header.Set("Sec-Fetch-Site", "cross-site")
	resp, _ = client.Do(reqBadCB)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest || *exchangeCalls != 0 {
		t.Fatalf("forged desktop_state must be rejected without exchange, got %d calls=%d", resp.StatusCode, *exchangeCalls)
	}

	// 4. 正确 desktop_state 从外部浏览器 cross-site 回跳：零内联脚本 HTML 且 status 变 succeeded
	reqCB, _ := http.NewRequest(http.MethodGet, desktopCallback+"?oauth_code=good&desktop_state="+url.QueryEscape(desktopState), nil)
	reqCB.Header.Set("Sec-Fetch-Site", "cross-site")
	resp, _ = client.Do(reqCB)
	htmlBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || strings.Contains(string(htmlBytes), "<script") {
		t.Fatalf("valid callback failed or contained script tag: %d %s", resp.StatusCode, htmlBytes)
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") {
		t.Fatalf("callback HTML missing strict CSP: %q", csp)
	}

	// 重放同一 state 必须被拒绝
	reqReplay, _ := http.NewRequest(http.MethodGet, desktopCallback+"?oauth_code=good&desktop_state="+url.QueryEscape(desktopState), nil)
	resp, _ = client.Do(reqReplay)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest || *exchangeCalls != 1 {
		t.Fatalf("replayed state must be rejected and CompleteOAuth called once, got %d calls=%d", resp.StatusCode, *exchangeCalls)
	}

	// 5. 轮询 status 获得脱敏账号且不含 token
	reqStat, _ := http.NewRequest(http.MethodGet, srv.URL()+"api/account/oauth/status?attemptId="+url.QueryEscape(started.AttemptID), nil)
	reqStat.AddCookie(capCookie)
	resp, _ = client.Do(reqStat)
	statBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var stat AccountOAuthStatusResult
	_ = json.Unmarshal(statBody, &stat)
	if resp.StatusCode != http.StatusOK || stat.Status != "succeeded" || stat.Account == nil || stat.Account.Username != "oauth_alice" {
		t.Fatalf("unexpected oauth status: %d %+v", resp.StatusCode, stat)
	}
}

func TestAccountOAuthCancelBlocksLateCallback(t *testing.T) {
	var openedURL string
	srv, origin, _, capCookie, exchangeCalls := startOAuthTestServer(t, true, func(raw string) { openedURL = raw })
	client := &http.Client{Timeout: 5 * time.Second}

	reqStart, _ := http.NewRequest(http.MethodPost, srv.URL()+"api/account/oauth/start", bytes.NewReader([]byte(`{"provider":"google"}`)))
	reqStart.Header.Set("Origin", origin)
	reqStart.Header.Set("Content-Type", "application/json")
	reqStart.AddCookie(capCookie)
	resp, _ := client.Do(reqStart)
	startBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /oauth/start failed: %d %s", resp.StatusCode, startBody)
	}
	var started AccountOAuthStartResult
	_ = json.Unmarshal(startBody, &started)

	reqCancel, _ := http.NewRequest(http.MethodPost, srv.URL()+"api/account/oauth/cancel", bytes.NewReader([]byte(`{"attemptId":"`+started.AttemptID+`"}`)))
	reqCancel.Header.Set("Origin", origin)
	reqCancel.Header.Set("Content-Type", "application/json")
	reqCancel.AddCookie(capCookie)
	resp, _ = client.Do(reqCancel)
	resp.Body.Close()

	parsedOpen, _ := url.Parse(openedURL)
	cbURL := parsedOpen.Query().Get("desktop_callback") + "?oauth_code=good&desktop_state=" + url.QueryEscape(parsedOpen.Query().Get("desktop_state"))
	reqCB, _ := http.NewRequest(http.MethodGet, cbURL, nil)
	resp, _ = client.Do(reqCB)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest || *exchangeCalls != 0 {
		t.Fatalf("cancelled attempt must block callback, got %d calls=%d", resp.StatusCode, *exchangeCalls)
	}
}
