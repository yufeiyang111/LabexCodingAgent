package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

func postUIJSON(t *testing.T, endpoint, origin string, cookie *http.Cookie, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(body))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Origin", origin)
	req.Header.Set("Content-Type", "application/json")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", endpoint, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

func getUI(t *testing.T, endpoint, origin string, cookie *http.Cookie) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Origin", origin)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", endpoint, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

func newRegisterServer(t *testing.T, envelope string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/devices/register" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(envelope))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func uiSession(t *testing.T, h *serviceHarness, caps ...tray.SessionCapability) (string, string, *http.Cookie, tray.HostSessionGrant) {
	t.Helper()
	grant, err := h.service.beginUIHostSession(caps...)
	if err != nil {
		t.Fatalf("beginUIHostSession: %v", err)
	}
	dashboardURL := h.service.hub.Snapshot().DashboardURL
	origin, cookie := uiExchangeCookie(t, dashboardURL, grant)
	return dashboardURL, origin, cookie, grant
}

func TestDesktopServiceUIPairThenUnpairUpdatesProjection(t *testing.T) {
	h := startServiceHarness(t, desktopServiceOptions{})
	h.waitState(t, tray.ConnectionStateUnpaired)
	dashboardURL, origin, cookie, _ := uiSession(t, h)

	// 未配对时解除配对必须 409 not_paired。
	code, body := postUIJSON(t, dashboardURL+"api/unpair", origin, cookie, `{}`)
	if code != http.StatusConflict || !strings.Contains(body, "not_paired") {
		t.Fatalf("未配对 unpair 必须 409 not_paired：%d %s", code, body)
	}

	register := newRegisterServer(t, `{"code":0,"message":"ok","data":{"deviceId":"dev-ui-pair","refreshToken":"tok-ui-pair-never-leak","status":"pending","nextStep":"confirm"}}`)
	code, body = postUIJSON(t, dashboardURL+"api/pair", origin, cookie,
		`{"serverUrl":"`+register.URL+`","code":"ABCD-1234"}`)
	if code != http.StatusOK {
		t.Fatalf("未配对 pair 必须 200：%d %s", code, body)
	}
	if strings.Contains(body, "tok-ui-pair-never-leak") || strings.Contains(body, "ABCD-1234") {
		t.Fatalf("pair 响应不得回显凭据或配对码：%s", body)
	}

	// 页面状态必须立刻更新，无需重启。
	snap := h.service.hub.Snapshot()
	if !snap.Paired || snap.DeviceID != "dev-ui-pair" {
		t.Fatalf("配对后投影必须立刻更新：%+v", snap)
	}

	// 已配对时再次配对必须 409 already_paired。
	code, body = postUIJSON(t, dashboardURL+"api/pair", origin, cookie,
		`{"serverUrl":"`+register.URL+`","code":"ABCD-5678"}`)
	if code != http.StatusConflict || !strings.Contains(body, "already_paired") {
		t.Fatalf("已配对 pair 必须 409 already_paired：%d %s", code, body)
	}

	// 解除配对后投影必须立刻回到未配对。
	code, body = postUIJSON(t, dashboardURL+"api/unpair", origin, cookie, `{}`)
	if code != http.StatusOK || !strings.Contains(body, `"paired":false`) {
		t.Fatalf("unpair 必须 200：%d %s", code, body)
	}
	snap = h.service.hub.Snapshot()
	if snap.Paired || snap.DeviceID != "" {
		t.Fatalf("解除配对后投影必须立刻更新：%+v", snap)
	}
	if _, err := h.store.Load(); !isNoCredentials(err) {
		t.Fatalf("本机凭据必须被清除：%v", err)
	}
}

func TestDesktopServiceUIPairMapsRejectedCodeAndUnavailableServer(t *testing.T) {
	h := startServiceHarness(t, desktopServiceOptions{})
	h.waitState(t, tray.ConnectionStateUnpaired)
	dashboardURL, origin, cookie, _ := uiSession(t, h)

	rejected := newRegisterServer(t, `{"code":-1102,"message":"配对码无效或已使用","data":{}}`)
	code, body := postUIJSON(t, dashboardURL+"api/pair", origin, cookie,
		`{"serverUrl":"`+rejected.URL+`","code":"ABCD-1234"}`)
	if code != http.StatusBadRequest || !strings.Contains(body, "pair_rejected") {
		t.Fatalf("配对码被拒必须 400 pair_rejected：%d %s", code, body)
	}

	closed := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	offlineURL := closed.URL
	closed.Close()
	code, body = postUIJSON(t, dashboardURL+"api/pair", origin, cookie,
		`{"serverUrl":"`+offlineURL+`","code":"ABCD-1234"}`)
	if code != http.StatusServiceUnavailable || !strings.Contains(body, "pairing_unavailable") {
		t.Fatalf("服务端不可达必须 503 pairing_unavailable：%d %s", code, body)
	}
}

func TestDesktopServiceUISettingsAndStorageClean(t *testing.T) {
	h := startServiceHarness(t, desktopServiceOptions{})
	h.waitState(t, tray.ConnectionStateUnpaired)
	dashboardURL, origin, cookie, _ := uiSession(t, h)

	// 1. 读设置：带状态目录与占用。
	code, body := getUI(t, dashboardURL+"api/settings", origin, cookie)
	if code != http.StatusOK {
		t.Fatalf("GET /api/settings 必须 200：%d %s", code, body)
	}
	var snapshot tray.SettingsSnapshot
	if err := json.Unmarshal([]byte(body), &snapshot); err != nil {
		t.Fatalf("decode settings: %v", err)
	}
	if snapshot.StateDir != h.stateDir {
		t.Fatalf("设置必须返回真实状态目录：%+v", snapshot)
	}

	// 2. 写设置：相对路径必须 400，且不得碰注册表。
	code, body = postUIJSON(t, dashboardURL+"api/settings", origin, cookie, `{"stateDir":"relative\\path"}`)
	if code != http.StatusBadRequest || !strings.Contains(body, "invalid_request") {
		t.Fatalf("相对路径必须 400 invalid_request：%d %s", code, body)
	}

	// 3. journal 不提供清理。
	code, body = postUIJSON(t, dashboardURL+"api/storage/clean", origin, cookie, `{"target":"journal"}`)
	if code != http.StatusBadRequest || !strings.Contains(body, "unsupported_target") {
		t.Fatalf("journal 必须 400 unsupported_target：%d %s", code, body)
	}

	// 4. 窗口开着时清理 UI 缓存必须 409 ui_cache_busy。
	lockfile := filepath.Join(h.stateDir, "ui-profile", "EBWebView", "lockfile")
	if err := os.MkdirAll(filepath.Dir(lockfile), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(lockfile, []byte("locked"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	code, body = postUIJSON(t, dashboardURL+"api/storage/clean", origin, cookie, `{"target":"ui-cache"}`)
	if code != http.StatusConflict || !strings.Contains(body, "ui_cache_busy") {
		t.Fatalf("窗口占用必须 409 ui_cache_busy：%d %s", code, body)
	}

	// 5. 清理统计历史后看板统计归零。
	seed, err := tray.OpenStatsStore(filepath.Join(h.stateDir, tray.StatsDBFileName))
	if err != nil {
		t.Fatalf("OpenStatsStore: %v", err)
	}
	for i := 0; i < 2; i++ {
		if err := seed.Record(tray.StatsRow{
			StartedAt:   time.Now(),
			WorkspaceID: "42",
			Outcome:     tray.StatsOutcomeOK,
			Files:       1,
			Total:       time.Millisecond,
		}); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}
	if err := seed.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	statsCode, statsBody := getUI(t, dashboardURL+"api/stats", origin, nil)
	if statsCode != http.StatusOK || !strings.Contains(statsBody, `"total":2`) {
		t.Fatalf("清理前统计必须可见：%d %s", statsCode, statsBody)
	}

	code, body = postUIJSON(t, dashboardURL+"api/storage/clean", origin, cookie, `{"target":"stats","scope":"all"}`)
	if code != http.StatusOK || !strings.Contains(body, `"removedRows":2`) {
		t.Fatalf("清理统计必须 200：%d %s", code, body)
	}
	statsCode, statsBody = getUI(t, dashboardURL+"api/stats", origin, nil)
	if statsCode != http.StatusOK || !strings.Contains(statsBody, `"total":0`) {
		t.Fatalf("清理后统计必须归零：%d %s", statsCode, statsBody)
	}
}

func TestDesktopServiceUINewEndpointsRequireCapabilitiesAndSession(t *testing.T) {
	h := startServiceHarness(t, desktopServiceOptions{})
	h.waitState(t, tray.ConnectionStateUnpaired)

	dashboardURL, origin, cookie, grant := uiSession(t, h, tray.CapabilitySync)

	for _, endpoint := range []string{"api/pair", "api/unpair", "api/storage/clean"} {
		code, body := postUIJSON(t, dashboardURL+endpoint, origin, cookie, `{}`)
		if code != http.StatusForbidden || !strings.Contains(body, "insufficient_capability") {
			t.Fatalf("%s 缺少权限必须 403：%d %s", endpoint, code, body)
		}
	}
	code, body := getUI(t, dashboardURL+"api/settings", origin, cookie)
	if code != http.StatusForbidden {
		t.Fatalf("GET /api/settings 缺少权限必须 403：%d %s", code, body)
	}

	h.service.endUIHostSession(grant.HostID)
	for _, endpoint := range []string{"api/pair", "api/unpair", "api/storage/clean"} {
		code, body := postUIJSON(t, dashboardURL+endpoint, origin, cookie, `{}`)
		if code != http.StatusUnauthorized {
			t.Fatalf("%s 撤销后必须 401：%d %s", endpoint, code, body)
		}
	}
	code, body = getUI(t, dashboardURL+"api/settings", origin, cookie)
	if code != http.StatusUnauthorized {
		t.Fatalf("GET /api/settings 撤销后必须 401：%d %s", code, body)
	}
}

func TestDesktopServiceUIUnpairRemovesCredentialsOnly(t *testing.T) {
	h := startServiceHarness(t, desktopServiceOptions{})
	h.waitState(t, tray.ConnectionStateUnpaired)
	dashboardURL, origin, cookie, _ := uiSession(t, h)

	if err := h.store.Save(device.Credentials{
		DeviceID:     "dev-ui-unpair",
		RefreshToken: "tok-ui-unpair-never-leak",
		ServerURL:    "https://labex.example.com",
		DeviceName:   "UNPAIR-PC",
	}); err != nil {
		t.Fatalf("Save: %v", err)
	}

	code, body := postUIJSON(t, dashboardURL+"api/unpair", origin, cookie, `{}`)
	if code != http.StatusOK || strings.Contains(body, "tok-ui-unpair-never-leak") {
		t.Fatalf("unpair 必须 200 且不回显凭据：%d %s", code, body)
	}
	if _, err := h.store.Load(); !isNoCredentials(err) {
		t.Fatalf("本机凭据必须被清除：%v", err)
	}
}
