package tray

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

// assetRefPattern 匹配 index.html 里带内容 hash 的产物引用。
var assetRefPattern = regexp.MustCompile(`(?:href|src)="\.?/?([^"]+\.(?:css|js))"`)

// extractAssetPath 从 index.html 里取出指定扩展名的第一个产物路径。
func extractAssetPath(html, ext string) string {
	for _, m := range assetRefPattern.FindAllStringSubmatch(html, -1) {
		if strings.HasSuffix(m[1], ext) {
			return strings.TrimPrefix(m[1], "./")
		}
	}
	return ""
}

func TestUIServerServesReadOnlyThemeAndStatusAndBlocksUnsafeRequests(t *testing.T) {
	hub := NewStateHub(AuthoritativeSources{
		DaemonVersion: "v1.0.10-test",
		StateDir:      `C:\Users\alice\AppData\Local\LabexAgent`,
		ConfigPath:    `C:\Users\alice\AppData\Local\LabexAgent\config.json`,
		ReadIdentity: func() IdentitySnapshot {
			return IdentitySnapshot{
				Paired:             true,
				DeviceID:           "dev-ui-1",
				DeviceName:         "UI-BOX",
				ServerURL:          "https://labex.example.com",
				CredentialLocation: "Windows 凭据管理器 (LabexAgent:device-credentials)",
			}
		},
		ReadBindings: func() ([]BindingStatus, error) {
			return []BindingStatus{{ProjectID: 42, LocalPath: `D:\work\demo`, Cursor: 9}}, nil
		},
	})
	hub.RefreshFromSources()
	hub.SetConnectionState("connected", "", 1, []string{"42"})

	srv, err := StartUIServer(hub)
	if err != nil {
		t.Fatalf("StartUIServer: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()

	if !strings.HasPrefix(srv.URL(), "http://127.0.0.1:") {
		t.Fatalf("UIServer must bind loopback IPv4, got %q", srv.URL())
	}

	// 1. 静态页面必须沿用 Web 端 --theme-* 变量。
	// Vite 产物带内容 hash，样式文件名不固定，所以先取 index.html 再解析出实际路径。
	indexResp, err := http.Get(srv.URL())
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	indexBody, _ := io.ReadAll(indexResp.Body)
	indexResp.Body.Close()
	if indexResp.StatusCode != http.StatusOK || !strings.Contains(string(indexBody), "LabexAgent") {
		t.Fatalf("GET / unexpected status=%d", indexResp.StatusCode)
	}
	if indexResp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing nosniff header")
	}

	cssPath := extractAssetPath(string(indexBody), ".css")
	if cssPath == "" {
		t.Fatalf("index.html 未引用任何样式文件：%s", indexBody)
	}
	themeResp, err := http.Get(srv.URL() + cssPath)
	if err != nil {
		t.Fatalf("GET %s: %v", cssPath, err)
	}
	themeBody, _ := io.ReadAll(themeResp.Body)
	themeResp.Body.Close()
	if themeResp.StatusCode != http.StatusOK {
		t.Fatalf("%s status = %d", cssPath, themeResp.StatusCode)
	}
	for _, token := range []string{"--theme-bg:", "--theme-surface:", "--theme-accent:", "--theme-radius:"} {
		if !strings.Contains(string(themeBody), token) {
			t.Fatalf("样式文件缺少 Web 端变量 %s", token)
		}
	}

	// 2. 产物里不能有内联脚本：CSP 是 default-src 'self'，内联脚本会被拒绝执行。
	if strings.Contains(strings.ToLower(string(indexBody)), "<script>") {
		t.Fatalf("index.html 含内联脚本，违反 default-src 'self' 的 CSP：%s", indexBody)
	}

	// 2. /api/status 只读返回权威投影，绝不含 refreshToken / sessionTicket
	statusResp, err := http.Get(srv.URL() + "api/status")
	if err != nil {
		t.Fatalf("GET /api/status: %v", err)
	}
	statusRaw, _ := io.ReadAll(statusResp.Body)
	statusResp.Body.Close()
	if statusResp.StatusCode != http.StatusOK {
		t.Fatalf("/api/status status = %d", statusResp.StatusCode)
	}
	if strings.Contains(strings.ToLower(string(statusRaw)), "refreshtoken") ||
		strings.Contains(strings.ToLower(string(statusRaw)), "sessionticket") {
		t.Fatalf("status API must never contain token fields: %s", statusRaw)
	}
	var payload Snapshot
	if err := json.Unmarshal(statusRaw, &payload); err != nil {
		t.Fatalf("decode /api/status: %v", err)
	}
	if payload.DeviceID != "dev-ui-1" || len(payload.Bindings) != 1 || payload.Bindings[0].Cursor != 9 {
		t.Fatalf("unexpected /api/status payload: %+v", payload)
	}

	// 3. 非 GET 请求必须被 405 拒绝（无任何写端口）
	postResp, err := http.Post(srv.URL()+"api/status", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatalf("POST /api/status: %v", err)
	}
	postResp.Body.Close()
	if postResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", postResp.StatusCode)
	}

	// 4. DNS Rebinding 防护：非法 Host 头返回 403
	req, _ := http.NewRequest(http.MethodGet, srv.URL()+"api/status", nil)
	req.Host = "evil.example.com"
	rebindingResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Host check request: %v", err)
	}
	rebindingResp.Body.Close()
	if rebindingResp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-loopback Host status = %d, want 403", rebindingResp.StatusCode)
	}
}

func TestUIServerMiddlewareRejectsAliasesEmptyHostCrossOriginAndOptions(t *testing.T) {
	hub := NewStateHub(AuthoritativeSources{DaemonVersion: "v1.0.10-test"})
	hub.RefreshFromSources()

	srv, err := StartUIServer(hub)
	if err != nil {
		t.Fatalf("StartUIServer: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()

	parsed, err := url.Parse(srv.URL())
	if err != nil {
		t.Fatalf("parse URL: %v", err)
	}
	port := parsed.Port()
	exactHost := "127.0.0.1:" + port
	exactOrigin := "http://" + exactHost

	// GET 与 HEAD 静态资源/状态应保持可用，且不返回 CORS 授权头。
	// 产物文件名带内容 hash，先从 index.html 解析出实际的 css/js 路径。
	indexResp, err := http.Get(srv.URL())
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	indexBody, _ := io.ReadAll(indexResp.Body)
	indexResp.Body.Close()
	cssPath := extractAssetPath(string(indexBody), ".css")
	jsPath := extractAssetPath(string(indexBody), ".js")
	if cssPath == "" || jsPath == "" {
		t.Fatalf("index.html 未引用 css/js 产物：%s", indexBody)
	}

	for _, method := range []string{http.MethodGet, http.MethodHead} {
		for _, path := range []string{"", cssPath, jsPath, "api/status"} {
			req, _ := http.NewRequest(method, srv.URL()+path, nil)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("%s %s: %v", method, path, err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("%s %s status = %d, want 200", method, path, resp.StatusCode)
			}
			if acao := resp.Header.Get("Access-Control-Allow-Origin"); acao != "" {
				t.Fatalf("%s %s unexpectedly sent Access-Control-Allow-Origin=%q", method, path, acao)
			}
			if resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
				t.Fatalf("%s %s missing security headers: %v", method, path, resp.Header)
			}
		}
	}

	// 同源 Origin 在 GET /api/status 上允许，其它别名/跨源必须拒绝。
	sameOriginReq, _ := http.NewRequest(http.MethodGet, srv.URL()+"api/status", nil)
	sameOriginReq.Header.Set("Origin", exactOrigin)
	sameOriginResp, err := http.DefaultClient.Do(sameOriginReq)
	if err != nil {
		t.Fatalf("GET same-origin: %v", err)
	}
	sameOriginResp.Body.Close()
	if sameOriginResp.StatusCode != http.StatusOK {
		t.Fatalf("GET same-origin status = %d, want 200", sameOriginResp.StatusCode)
	}

	// 拒绝 localhost 别名、无端口 Host、错误端口 Host、IPv6 Host。
	badHosts := []string{
		"localhost:" + port,
		"127.0.0.1",
		"127.0.0.1:1",
		"[::1]:" + port,
		"evil.example.com:" + port,
	}
	for _, host := range badHosts {
		for _, target := range []string{"", "api/status"} {
			req, _ := http.NewRequest(http.MethodGet, srv.URL()+target, nil)
			req.Host = host
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("GET %q with Host %q: %v", target, host, err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden {
				t.Fatalf("GET %q with bad Host %q got %d, want 403", target, host, resp.StatusCode)
			}
		}
	}

	// 空 Host（直接通过 Handler 验证，防止绕过）。
	emptyHostReq := httptest.NewRequest(http.MethodGet, exactOrigin+"/api/status", nil)
	emptyHostReq.Host = ""
	emptyHostRec := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(emptyHostRec, emptyHostReq)
	if emptyHostRec.Code != http.StatusForbidden {
		t.Fatalf("empty Host got %d, want 403", emptyHostRec.Code)
	}

	// 拒绝跨源/别名 Origin 与跨站 Sec-Fetch-Site。
	badOrigins := []string{
		"https://evil.example.com",
		"http://localhost:" + port,
		"https://" + exactHost,
		"http://127.0.0.1:1",
		exactOrigin + "/",
		"null",
	}
	for _, origin := range badOrigins {
		req, _ := http.NewRequest(http.MethodGet, srv.URL()+"api/status", nil)
		req.Header.Set("Origin", origin)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET with Origin %q: %v", origin, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("GET /api/status with Origin %q got %d, want 403", origin, resp.StatusCode)
		}
		if acao := resp.Header.Get("Access-Control-Allow-Origin"); acao != "" {
			t.Fatalf("rejected Origin %q must not emit ACAO=%q", origin, acao)
		}
	}

	for _, sfs := range []string{"cross-site", "same-site"} {
		req, _ := http.NewRequest(http.MethodGet, srv.URL()+"api/status", nil)
		req.Header.Set("Sec-Fetch-Site", sfs)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET Sec-Fetch-Site %q: %v", sfs, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("GET Sec-Fetch-Site %q got %d, want 403", sfs, resp.StatusCode)
		}
	}

	// 拒绝 OPTIONS 预检（不授予 CORS 也不回 200/204）。
	for _, path := range []string{"", "api/status", "api/session", "api/sync", "api/shutdown"} {
		req, _ := http.NewRequest(http.MethodOptions, srv.URL()+path, nil)
		req.Header.Set("Origin", "https://evil.example.com")
		req.Header.Set("Access-Control-Request-Method", http.MethodPost)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("OPTIONS %q: %v", path, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("OPTIONS %q got %d, want 403/405", path, resp.StatusCode)
		}
		if acao := resp.Header.Get("Access-Control-Allow-Origin"); acao != "" {
			t.Fatalf("OPTIONS %q unexpectedly sent ACAO=%q", path, acao)
		}
		// 即使同源发 OPTIONS 也必须返回 405。
		reqSame, _ := http.NewRequest(http.MethodOptions, srv.URL()+path, nil)
		reqSame.Header.Set("Origin", exactOrigin)
		respSame, err := http.DefaultClient.Do(reqSame)
		if err != nil {
			t.Fatalf("same-origin OPTIONS %q: %v", path, err)
		}
		respSame.Body.Close()
		if respSame.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("same-origin OPTIONS %q got %d, want 405", path, respSame.StatusCode)
		}
	}

	// 未知 /api 路径必须返回 404。
	unknownResp, err := http.Get(srv.URL() + "api/unknown")
	if err != nil {
		t.Fatalf("GET /api/unknown: %v", err)
	}
	unknownResp.Body.Close()
	if unknownResp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET /api/unknown got %d, want 404", unknownResp.StatusCode)
	}
}
