package tray

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func startActionTestUIServer(t *testing.T, clock *fakeClock, opts UIServerOptions) (*UIServer, string, string) {
	t.Helper()
	if opts.Sessions == nil {
		cfg := UISessionConfig{BootstrapTTL: 30 * time.Second, SessionTTL: time.Hour}
		if clock != nil {
			cfg.Now = clock.Now
		}
		opts.Sessions = NewUISessionManager(cfg)
	}
	hub := NewStateHub(AuthoritativeSources{DaemonVersion: "v1.0.10-test"})
	hub.RefreshFromSources()

	srv, err := StartUIServerWithOptions(hub, opts)
	if err != nil {
		t.Fatalf("StartUIServerWithOptions: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})

	parsed, err := url.Parse(srv.URL())
	if err != nil {
		t.Fatalf("parse URL: %v", err)
	}
	exactOrigin := parsed.Scheme + "://" + parsed.Host
	return srv, parsed.Port(), exactOrigin
}

func doJSONPost(t *testing.T, endpoint, host, origin, contentType, body string, cookies ...*http.Cookie) (*http.Response, string) {
	t.Helper()
	var bodyReader io.Reader
	if body != "" {
		bodyReader = strings.NewReader(body)
	}
	req, err := http.NewRequest(http.MethodPost, endpoint, bodyReader)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if host != "" {
		req.Host = host
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for _, c := range cookies {
		if c != nil {
			req.AddCookie(c)
		}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do POST %s: %v", endpoint, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp, string(raw)
}

func exchangeSessionViaHTTP(t *testing.T, baseURL, origin, token string) *http.Cookie {
	t.Helper()
	resp, body := doJSONPost(t, baseURL+"api/session", "", origin, "application/json; charset=utf-8", `{"bootstrap":"`+token+`"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/session status=%d body=%s", resp.StatusCode, body)
	}
	if strings.Contains(body, token) {
		t.Fatalf("session exchange body must not echo bootstrap token: %s", body)
	}
	var found *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == SessionCookieName {
			found = c
		}
	}
	assertSessionCookieStrictAttributes(t, found)
	if strings.Contains(body, found.Value) {
		t.Fatalf("session exchange body must not contain session secret: %s", body)
	}
	return found
}

func TestUIServerSessionExchangeLifecycleAndRejections(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 8, 13, 0, 0, 0, time.UTC))
	var syncCalls atomic.Int32
	srv, port, exactOrigin := startActionTestUIServer(t, clock, UIServerOptions{
		OnSync: func(context.Context) error {
			syncCalls.Add(1)
			return nil
		},
	})

	grant, err := srv.Sessions().IssueBootstrap("", CapabilitySync, CapabilityShutdown)
	if err != nil {
		t.Fatalf("IssueBootstrap: %v", err)
	}
	validPayload := `{"bootstrap":"` + grant.BootstrapToken + `"}`

	// 非法请求绝不能消费一次性 bootstrap。
	rejectCases := []struct {
		name        string
		url         string
		host        string
		origin      string
		contentType string
		body        string
		wantStatus  int
	}{
		{"localhost_host", srv.URL() + "api/session", "localhost:" + port, exactOrigin, "application/json", validPayload, http.StatusForbidden},
		{"missing_origin", srv.URL() + "api/session", "", "", "application/json", validPayload, http.StatusForbidden},
		{"localhost_origin", srv.URL() + "api/session", "", "http://localhost:" + port, "application/json", validPayload, http.StatusForbidden},
		{"evil_origin", srv.URL() + "api/session", "", "https://evil.example.com", "application/json", validPayload, http.StatusForbidden},
		{"missing_ct", srv.URL() + "api/session", "", exactOrigin, "", validPayload, http.StatusUnsupportedMediaType},
		{"form_ct", srv.URL() + "api/session", "", exactOrigin, "application/x-www-form-urlencoded", validPayload, http.StatusUnsupportedMediaType},
		{"text_ct", srv.URL() + "api/session", "", exactOrigin, "text/plain", validPayload, http.StatusUnsupportedMediaType},
		{"query_bootstrap", srv.URL() + "api/session?bootstrap=" + grant.BootstrapToken, "", exactOrigin, "application/json", validPayload, http.StatusBadRequest},
		{"unknown_field", srv.URL() + "api/session", "", exactOrigin, "application/json", `{"bootstrap":"` + grant.BootstrapToken + `","projectId":42}`, http.StatusBadRequest},
		{"trailing_json", srv.URL() + "api/session", "", exactOrigin, "application/json", validPayload + `{}`, http.StatusBadRequest},
		{"empty_token", srv.URL() + "api/session", "", exactOrigin, "application/json", `{"bootstrap":""}`, http.StatusBadRequest},
	}
	for _, tc := range rejectCases {
		resp, body := doJSONPost(t, tc.url, tc.host, tc.origin, tc.contentType, tc.body)
		if resp.StatusCode != tc.wantStatus {
			t.Fatalf("%s status=%d want=%d body=%s", tc.name, resp.StatusCode, tc.wantStatus, body)
		}
		if len(resp.Cookies()) != 0 {
			t.Fatalf("%s must not issue session cookie", tc.name)
		}
	}

	// GET/OPTIONS /api/session 均被拒绝。
	for _, method := range []string{http.MethodGet, http.MethodOptions} {
		req, _ := http.NewRequest(method, srv.URL()+"api/session", nil)
		req.Header.Set("Origin", exactOrigin)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s /api/session: %v", method, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("%s /api/session got %d, want 405", method, resp.StatusCode)
		}
	}

	// 合法兑换成功，且重复兑换立即失败。
	cookie := exchangeSessionViaHTTP(t, srv.URL(), exactOrigin, grant.BootstrapToken)
	respAgain, _ := doJSONPost(t, srv.URL()+"api/session", "", exactOrigin, "application/json", validPayload)
	if respAgain.StatusCode != http.StatusUnauthorized {
		t.Fatalf("reused bootstrap got %d, want 401", respAgain.StatusCode)
	}

	// /api/status 在已签发 session 时也绝不泄漏凭据或秘密。
	statusResp, err := http.Get(srv.URL() + "api/status")
	if err != nil {
		t.Fatalf("GET /api/status: %v", err)
	}
	statusRaw, _ := io.ReadAll(statusResp.Body)
	statusResp.Body.Close()
	if strings.Contains(string(statusRaw), grant.BootstrapToken) || strings.Contains(string(statusRaw), cookie.Value) {
		t.Fatalf("/api/status leaked secret: %s", statusRaw)
	}

	// 过期 bootstrap 失败。
	expGrant, err := srv.Sessions().IssueBootstrap("", CapabilitySync)
	if err != nil {
		t.Fatalf("IssueBootstrap(exp): %v", err)
	}
	clock.Advance(31 * time.Second)
	expResp, expBody := doJSONPost(t, srv.URL()+"api/session", "", exactOrigin, "application/json", `{"bootstrap":"`+expGrant.BootstrapToken+`"}`)
	if expResp.StatusCode != http.StatusUnauthorized || !strings.Contains(expBody, "bootstrap_expired") {
		t.Fatalf("expired bootstrap got %d body=%s", expResp.StatusCode, expBody)
	}
}

func TestUIServerSyncAndShutdownAuthOriginBusinessArgsAndRevocation(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 8, 13, 0, 0, 0, time.UTC))
	var syncCalls atomic.Int32
	srv, port, exactOrigin := startActionTestUIServer(t, clock, UIServerOptions{
		OnSync: func(context.Context) error {
			syncCalls.Add(1)
			return nil
		},
	})

	grant, err := srv.Sessions().IssueBootstrap("host-main", CapabilitySync, CapabilityShutdown)
	if err != nil {
		t.Fatalf("IssueBootstrap: %v", err)
	}
	cookie := exchangeSessionViaHTTP(t, srv.URL(), exactOrigin, grant.BootstrapToken)

	// 任意非法请求均不得进入 OnSync。
	badActionRequests := []struct {
		name   string
		url    string
		host   string
		origin string
		ct     string
		body   string
		cookie *http.Cookie
		want   int
	}{
		{"no_cookie", srv.URL() + "api/sync", "", exactOrigin, "application/json", `{}`, nil, http.StatusUnauthorized},
		{"bad_cookie", srv.URL() + "api/sync", "", exactOrigin, "application/json", `{}`, &http.Cookie{Name: SessionCookieName, Value: "forged-secret"}, http.StatusUnauthorized},
		{"localhost_host", srv.URL() + "api/sync", "localhost:" + port, exactOrigin, "application/json", `{}`, cookie, http.StatusForbidden},
		{"missing_origin", srv.URL() + "api/sync", "", "", "application/json", `{}`, cookie, http.StatusForbidden},
		{"wrong_port_origin", srv.URL() + "api/sync", "", "http://127.0.0.1:1", "application/json", `{}`, cookie, http.StatusForbidden},
		{"localhost_origin", srv.URL() + "api/sync", "", "http://localhost:" + port, "application/json", `{}`, cookie, http.StatusForbidden},
		{"wrong_ct", srv.URL() + "api/sync", "", exactOrigin, "text/plain", `{}`, cookie, http.StatusUnsupportedMediaType},
		{"query_param", srv.URL() + "api/sync?projectId=42", "", exactOrigin, "application/json", `{}`, cookie, http.StatusBadRequest},
		{"arg_project_id", srv.URL() + "api/sync", "", exactOrigin, "application/json", `{"projectId":42}`, cookie, http.StatusBadRequest},
		{"arg_path", srv.URL() + "api/sync", "", exactOrigin, "application/json", `{"path":"D:\\secret"}`, cookie, http.StatusBadRequest},
		{"arg_device_id", srv.URL() + "api/sync", "", exactOrigin, "application/json", `{"deviceId":"dev-1"}`, cookie, http.StatusBadRequest},
		{"arg_command", srv.URL() + "api/sync", "", exactOrigin, "application/json", `{"command":"whoami"}`, cookie, http.StatusBadRequest},
		{"null_body", srv.URL() + "api/sync", "", exactOrigin, "application/json", `null`, cookie, http.StatusBadRequest},
		{"array_body", srv.URL() + "api/sync", "", exactOrigin, "application/json", `[]`, cookie, http.StatusBadRequest},
	}
	for _, tc := range badActionRequests {
		resp, body := doJSONPost(t, tc.url, tc.host, tc.origin, tc.ct, tc.body, tc.cookie)
		if resp.StatusCode != tc.want {
			t.Fatalf("%s got %d want %d body=%s", tc.name, resp.StatusCode, tc.want, body)
		}
	}
	// 重复同名 cookie 必须拒绝。
	dupResp, _ := doJSONPost(t, srv.URL()+"api/sync", "", exactOrigin, "application/json", `{}`,
		cookie, &http.Cookie{Name: SessionCookieName, Value: "other"})
	if dupResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("duplicate cookie got %d, want 401", dupResp.StatusCode)
	}
	if syncCalls.Load() != 0 {
		t.Fatalf("rejected requests must not trigger OnSync, got %d", syncCalls.Load())
	}

	// 空 body 与 {} 均允许触发，且返回 202（未声称完成）。
	for _, validBody := range []string{"", "{}"} {
		resp, raw := doJSONPost(t, srv.URL()+"api/sync", "", exactOrigin, "application/json", validBody, cookie)
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("valid POST /api/sync (%q) got %d body=%s", validBody, resp.StatusCode, raw)
		}
		var out struct {
			Accepted  bool   `json:"accepted"`
			Completed bool   `json:"completed"`
			Status    string `json:"status"`
		}
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatalf("decode /api/sync response: %v", err)
		}
		if !out.Accepted || out.Completed || out.Status != "accepted" {
			t.Fatalf("POST /api/sync must report accepted & not completed: %+v", out)
		}
	}
	if syncCalls.Load() != 2 {
		t.Fatalf("syncCalls = %d, want 2", syncCalls.Load())
	}

	// capability 校验：仅授予 sync 权限的 session 不能调用 /api/shutdown。
	syncOnlyGrant, err := srv.Sessions().IssueBootstrap("host-sync-only", CapabilitySync)
	if err != nil {
		t.Fatalf("IssueBootstrap(sync-only): %v", err)
	}
	syncOnlyCookie := exchangeSessionViaHTTP(t, srv.URL(), exactOrigin, syncOnlyGrant.BootstrapToken)
	capResp, capBody := doJSONPost(t, srv.URL()+"api/shutdown", "", exactOrigin, "application/json", `{}`, syncOnlyCookie)
	if capResp.StatusCode != http.StatusForbidden || !strings.Contains(capBody, "insufficient_capability") {
		t.Fatalf("sync-only cookie on /api/shutdown got %d body=%s", capResp.StatusCode, capBody)
	}

	// Host 撤销后，旧 cookie 立刻无法再同步或退出。
	grant.Revoke()
	revSyncResp, _ := doJSONPost(t, srv.URL()+"api/sync", "", exactOrigin, "application/json", `{}`, cookie)
	revStopResp, _ := doJSONPost(t, srv.URL()+"api/shutdown", "", exactOrigin, "application/json", `{}`, cookie)
	if revSyncResp.StatusCode != http.StatusUnauthorized || revStopResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked cookie must fail sync=%d shutdown=%d", revSyncResp.StatusCode, revStopResp.StatusCode)
	}

	// 会话过期后也不能再执行写动作。
	clock.Advance(2 * time.Hour)
	expSyncResp, _ := doJSONPost(t, srv.URL()+"api/sync", "", exactOrigin, "application/json", `{}`, syncOnlyCookie)
	if expSyncResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expired cookie on /api/sync got %d, want 401", expSyncResp.StatusCode)
	}
}

func TestUIServerShutdownWritesCompleteResponseBeforeAsyncCleanupAndNeverDeadlocks(t *testing.T) {
	shutdownEntered := make(chan struct{}, 1)
	shutdownRelease := make(chan struct{})
	httpShutdownDone := make(chan struct{})
	var srvRef *UIServer
	var mu sync.Mutex
	var events []string
	record := func(step string) {
		mu.Lock()
		events = append(events, step)
		mu.Unlock()
	}

	srv, _, exactOrigin := startActionTestUIServer(t, nil, UIServerOptions{
		BeforeShutdown: func() bool {
			record("before_shutdown")
			return true
		},
		OnShutdown: func() {
			record("on_shutdown_entered")
			close(shutdownEntered)
			<-shutdownRelease
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = srvRef.Shutdown(ctx)
			record("http_shutdown_done")
			close(httpShutdownDone)
		},
	})
	srvRef = srv
	t.Cleanup(func() {
		select {
		case <-shutdownRelease:
		default:
			close(shutdownRelease)
		}
	})

	grant, err := srv.Sessions().IssueBootstrap("", CapabilitySync, CapabilityShutdown)
	if err != nil {
		t.Fatalf("IssueBootstrap: %v", err)
	}
	cookie := exchangeSessionViaHTTP(t, srv.URL(), exactOrigin, grant.BootstrapToken)

	// 请求在 OnShutdown 仍卡在 barrier 时就必须收到完整 HTTP 202 响应，
	// 证明 handler 没有在内部阻塞等待 Shutdown()，也没有截断响应。
	resp, body := doJSONPost(t, srv.URL()+"api/shutdown", "", exactOrigin, "application/json", `{}`, cookie)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /api/shutdown got %d body=%s", resp.StatusCode, body)
	}
	var out struct {
		Stopping bool   `json:"stopping"`
		Status   string `json:"status"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("decode shutdown body %q: %v", body, err)
	}
	if !out.Stopping || out.Status != "stopping" {
		t.Fatalf("unexpected shutdown payload: %+v", out)
	}

	select {
	case <-shutdownEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("OnShutdown must start asynchronously")
	}

	close(shutdownRelease)
	select {
	case <-httpShutdownDone:
	case <-time.After(2 * time.Second):
		t.Fatal("UIServer.Shutdown did not complete in time")
	}
	mu.Lock()
	got := append([]string(nil), events...)
	mu.Unlock()
	if len(got) != 3 || got[0] != "before_shutdown" || got[1] != "on_shutdown_entered" || got[2] != "http_shutdown_done" {
		t.Fatalf("unexpected event order: %v", got)
	}
}
