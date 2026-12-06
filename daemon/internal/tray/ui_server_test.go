package tray

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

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

	// 1. 静态页面与 theme.css 必须沿用 Web 端 --theme-* 变量
	themeResp, err := http.Get(srv.URL() + "theme.css")
	if err != nil {
		t.Fatalf("GET theme.css: %v", err)
	}
	themeBody, _ := io.ReadAll(themeResp.Body)
	themeResp.Body.Close()
	if themeResp.StatusCode != http.StatusOK {
		t.Fatalf("theme.css status = %d", themeResp.StatusCode)
	}
	for _, token := range []string{"--theme-bg:", "--theme-surface:", "--theme-accent:", "--theme-radius:"} {
		if !strings.Contains(string(themeBody), token) {
			t.Fatalf("theme.css missing Web token %s", token)
		}
	}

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
