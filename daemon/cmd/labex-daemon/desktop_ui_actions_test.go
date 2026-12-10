package main

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	daemonsync "github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

type controllableSyncWSS struct {
	srv         *httptest.Server
	hellos      atomic.Int32
	pulls       atomic.Int32
	applied     atomic.Int32
	pullSeen    chan struct{}
	appliedSeen chan struct{}

	mu         sync.Mutex
	activeConn *websocket.Conn
	autoBatch  bool
}

func newControllableSyncWSS(t *testing.T) *controllableSyncWSS {
	t.Helper()
	w := &controllableSyncWSS{
		pullSeen:    make(chan struct{}, 16),
		appliedSeen: make(chan struct{}, 16),
	}
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	w.srv = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(rw, r, nil)
		if err != nil {
			return
		}
		w.mu.Lock()
		w.activeConn = conn
		w.mu.Unlock()
		defer func() {
			w.mu.Lock()
			if w.activeConn == conn {
				w.activeConn = nil
			}
			w.mu.Unlock()
			_ = conn.Close()
		}()
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var env struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(raw, &env) != nil {
				continue
			}
			switch env.Type {
			case "auth.hello":
				w.hellos.Add(1)
				_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"id":"ack","type":"auth.hello_ack","payload":{"session_ticket":"tk-ui-never-leak","session_ttl_ms":60000,"heartbeat_interval_ms":30000,"pending_counts":0}}`))
			case "sync.pull":
				w.pulls.Add(1)
				w.pullSeen <- struct{}{}
				w.mu.Lock()
				auto := w.autoBatch
				w.mu.Unlock()
				if auto {
					sendEmptyBatchFrame(conn, "42")
				}
			case "sync.applied":
				w.applied.Add(1)
				w.appliedSeen <- struct{}{}
			}
		}
	}))
	t.Cleanup(w.srv.Close)
	return w
}

func (w *controllableSyncWSS) setAutoBatch(enabled bool) {
	w.mu.Lock()
	w.autoBatch = enabled
	w.mu.Unlock()
}

func (w *controllableSyncWSS) closeActiveConn() {
	w.mu.Lock()
	conn := w.activeConn
	w.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}

func (w *controllableSyncWSS) deliverEmptyBatch(t *testing.T, workspaceID string) {
	t.Helper()
	w.mu.Lock()
	conn := w.activeConn
	w.mu.Unlock()
	if conn == nil {
		t.Fatal("WSS activeConn is nil")
	}
	sendEmptyBatchFrame(conn, workspaceID)
}

func sendEmptyBatchFrame(conn *websocket.Conn, workspaceID string) {
	pkg := []byte(`{"workspaceId":"` + workspaceID + `","projectId":` + workspaceID + `,"changeSets":[],"changedFiles":[]}`)
	payload := map[string]any{
		"workspace_id": workspaceID,
		"batch_id":     "batch-empty",
		"channel":      "wss-single-frame",
		"payload":      base64.StdEncoding.EncodeToString(pkg),
	}
	raw, _ := json.Marshal(map[string]any{
		"id":      "batch-1",
		"type":    "sync.batch",
		"payload": payload,
	})
	_ = conn.WriteMessage(websocket.TextMessage, raw)
}

func uiExchangeCookie(t *testing.T, baseURL string, grant tray.HostSessionGrant) (string, *http.Cookie) {
	t.Helper()
	parsed, err := url.Parse(baseURL)
	if err != nil {
		t.Fatalf("parse dashboard URL: %v", err)
	}
	origin := parsed.Scheme + "://" + parsed.Host
	req, err := http.NewRequest(http.MethodPost, baseURL+"api/session", strings.NewReader(`{"bootstrap":"`+grant.BootstrapToken+`"}`))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Origin", origin)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /api/session: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("POST /api/session got %d body=%s", resp.StatusCode, raw)
	}
	for _, c := range resp.Cookies() {
		if c.Name == tray.SessionCookieName {
			return origin, c
		}
	}
	t.Fatal("POST /api/session did not set cookie")
	return "", nil
}

func postUIAction(t *testing.T, endpoint, origin string, cookie *http.Cookie) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(`{}`))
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

func waitForSyncProjectionIdle(t *testing.T, hub *tray.StateHub) tray.Snapshot {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snap := hub.Snapshot()
		if !snap.Syncing && len(snap.ActiveSyncs) == 0 && len(snap.RecentSyncs) > 0 {
			return snap
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("同步投影未完成归零：%+v", hub.Snapshot())
	return tray.Snapshot{}
}

func TestDesktopServiceUIActionsSyncStatesHostRevocationAndNoSecretLeaks(t *testing.T) {
	wss := newControllableSyncWSS(t)
	closedSrv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	offlineURL := closedSrv.URL
	closedSrv.Close()

	h := startServiceHarness(t, desktopServiceOptions{})
	h.waitState(t, tray.ConnectionStateUnpaired)
	dashboardURL := h.service.hub.Snapshot().DashboardURL

	grant, err := h.service.beginUIHostSession()
	if err != nil {
		t.Fatalf("beginUIHostSession: %v", err)
	}
	origin, cookie := uiExchangeCookie(t, dashboardURL, grant)

	// 1. 未配对时 /api/sync 返回明确错误。
	statusCode, body := postUIAction(t, dashboardURL+"api/sync", origin, cookie)
	if statusCode != http.StatusConflict || !strings.Contains(body, `"not_paired"`) {
		t.Fatalf("unpaired POST /api/sync got %d body=%s", statusCode, body)
	}

	// 2. 已配对无绑定时 /api/sync 返回 no_bindings，且匿名 status 不含任何凭据/票据/会话秘密。
	saveTestCredentials(t, h.store, wss.srv.URL)
	h.waitStatus(t, device.StateConnected, true)
	statusResp, err := http.Get(dashboardURL + "api/status")
	if err != nil {
		t.Fatalf("GET /api/status: %v", err)
	}
	statusRaw, _ := io.ReadAll(statusResp.Body)
	statusResp.Body.Close()
	for _, secret := range []string{"tok-service-never-leak", "tk-ui-never-leak", grant.BootstrapToken, cookie.Value, "refreshToken", "sessionTicket"} {
		if strings.Contains(string(statusRaw), secret) {
			t.Fatalf("/api/status 泄漏敏感字段或令牌 %q：%s", secret, statusRaw)
		}
	}

	statusCode, body = postUIAction(t, dashboardURL+"api/sync", origin, cookie)
	if statusCode != http.StatusConflict || !strings.Contains(body, `"no_bindings"`) {
		t.Fatalf("no bindings POST /api/sync got %d body=%s", statusCode, body)
	}

	// 3. 有绑定但离线时（凭据指向关闭端口）返回明确离线错误，不能伪装成功。
	workDir := newTestWorkspace(t)
	writeTestConfig(t, h.stateDir, []device.Binding{{ProjectID: 42, LocalPath: workDir}})
	if err := h.store.Save(device.Credentials{
		DeviceID:     "dev-service-offline",
		RefreshToken: "tok-service-never-leak",
		ServerURL:    offlineURL,
		DeviceName:   "OFFLINE-PC",
	}); err != nil {
		t.Fatalf("Save offline creds: %v", err)
	}
	h.waitStatus(t, device.StateRetry, true)
	statusCode, body = postUIAction(t, dashboardURL+"api/sync", origin, cookie)
	if statusCode != http.StatusServiceUnavailable || !strings.Contains(body, `"device_offline"`) {
		t.Fatalf("offline POST /api/sync got %d body=%s", statusCode, body)
	}

	// 4. 在线时发 /api/sync：先停留在 pull_sent 不回包，验证 202 只表示已接受且第二次返回 409 sync_busy。
	if err := h.store.Save(device.Credentials{
		DeviceID:     "dev-service-online",
		RefreshToken: "tok-service-never-leak",
		ServerURL:    wss.srv.URL,
		DeviceName:   "ONLINE-PC",
	}); err != nil {
		t.Fatalf("Save online creds: %v", err)
	}
	h.waitStatus(t, device.StateConnected, true)

	statusCode, body = postUIAction(t, dashboardURL+"api/sync", origin, cookie)
	if statusCode != http.StatusAccepted || !strings.Contains(body, `"accepted":true`) || !strings.Contains(body, `"completed":false`) {
		t.Fatalf("online POST /api/sync got %d body=%s", statusCode, body)
	}
	awaitSignal(t, wss.pullSeen, "POST /api/sync 必须触发一次真实 sync.pull")
	snap := h.service.hub.Snapshot()
	if !snap.Syncing || len(snap.ActiveSyncs) != 1 || snap.ActiveSyncs[0].Phase != string(daemonsync.PhasePullSent) {
		t.Fatalf("202 返回后状态必须是进行中而非完成：%+v", snap)
	}

	busyCode, busyBody := postUIAction(t, dashboardURL+"api/sync", origin, cookie)
	if busyCode != http.StatusConflict || !strings.Contains(busyBody, `"sync_busy"`) {
		t.Fatalf("busy POST /api/sync got %d body=%s", busyCode, busyBody)
	}
	if wss.pulls.Load() != 1 {
		t.Fatalf("busy 时不得发出第二个 sync.pull，实际=%d", wss.pulls.Load())
	}

	// 通过同一真实 WSS 下发空包并完成 sync.applied，之后才能再次拉取。
	wss.deliverEmptyBatch(t, "42")
	awaitSignal(t, wss.appliedSeen, "空页同步应发出 sync.applied")
	doneSnap := waitForSyncProjectionIdle(t, h.service.hub)
	if doneSnap.RecentSyncs[0].State != string(daemonsync.PhaseCompleted) {
		t.Fatalf("同步完成记录必须是 completed：%+v", doneSnap.RecentSyncs[0])
	}

	wss.setAutoBatch(true)
	okCode, okBody := postUIAction(t, dashboardURL+"api/sync", origin, cookie)
	if okCode != http.StatusAccepted {
		t.Fatalf("retry after completion got %d body=%s", okCode, okBody)
	}
	awaitSignal(t, wss.pullSeen, "完成后应能再次发起 sync.pull")
	awaitSignal(t, wss.appliedSeen, "第二次同步应完成 sync.applied")
	waitForSyncProjectionIdle(t, h.service.hub)

	// 5. Host 关闭/崩溃调用 endUIHostSession 后旧 cookie 必须立即失效；重开窗口才可继续操作。
	h.service.endUIHostSession(grant.HostID)
	revSyncCode, _ := postUIAction(t, dashboardURL+"api/sync", origin, cookie)
	revStopCode, _ := postUIAction(t, dashboardURL+"api/shutdown", origin, cookie)
	if revSyncCode != http.StatusUnauthorized || revStopCode != http.StatusUnauthorized {
		t.Fatalf("host 关闭撤销后旧 cookie 必须失效，sync=%d shutdown=%d", revSyncCode, revStopCode)
	}

	grant2, err := h.service.beginUIHostSession()
	if err != nil {
		t.Fatalf("reopen beginUIHostSession: %v", err)
	}
	_, cookie2 := uiExchangeCookie(t, dashboardURL, grant2)
	nextCode, nextBody := postUIAction(t, dashboardURL+"api/sync", origin, cookie2)
	if nextCode != http.StatusAccepted {
		t.Fatalf("reopened UI host sync got %d body=%s", nextCode, nextBody)
	}
	awaitSignal(t, wss.pullSeen, "重开窗口后的新 session 应能继续触发 sync.pull")
	awaitSignal(t, wss.appliedSeen, "重开窗口后的同步应完成")
}
