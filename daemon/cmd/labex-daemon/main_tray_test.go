package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/dirlock"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

type cliTestTrayHost struct {
	ready     chan trayHostHandle
	failCount atomic.Int32
}

type trayHostHandle struct {
	hub  *tray.StateHub
	ctrl *tray.Controller
}

func (h *cliTestTrayHost) Run(ctx context.Context, hub *tray.StateHub, ctrl *tray.Controller) error {
	h.ready <- trayHostHandle{hub: hub, ctrl: ctrl}
	<-ctx.Done()
	return nil
}

func TestRunTrayLifecycleProjectsStateTriggersSyncAndReleasesLockOnQuit(t *testing.T) {
	cfgRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)

	workDir := filepath.Join(cfgRoot, "workspace")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}

	var pullCount atomic.Int32
	wsClosed := make(chan struct{}, 2)
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/ws/device" {
			http.NotFound(w, r)
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				select {
				case wsClosed <- struct{}{}:
				default:
				}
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
				_ = conn.WriteMessage(websocket.TextMessage, []byte(
					`{"id":"ack-1","type":"auth.hello_ack","payload":{"session_ticket":"tk-tray-secret","session_ttl_ms":60000,"heartbeat_interval_ms":30000,"pending_counts":0}}`))
			case "sync.pull":
				pullCount.Add(1)
				pkgBytes := []byte(`{"workspaceId":"42","projectId":42,"afterChangeSetId":11,"changeSets":[{"changeSetId":11,"taskId":1,"status":"applied","files":[{"changeId":"c11","changeSetId":11,"relativePath":"tray-check.txt","changeType":"create","status":"applied","afterExisted":true,"afterContent":"from-tray\n"}]}],"changedFiles":[],"hasMore":false}`)
				b64 := base64.StdEncoding.EncodeToString(pkgBytes)
				batchMsg := fmt.Sprintf(`{"id":"b-1","type":"sync.batch","payload":{"workspace_id":"42","batch_id":"cs11","channel":"wss-single-frame","payload_bytes":%d,"file_count":1,"after_change_set_id":11,"has_more":false,"next_cursor":{"after_change_set_id":11},"payload":%q}}`, len(pkgBytes), b64)
				_ = conn.WriteMessage(websocket.TextMessage, []byte(batchMsg))
			}
		}
	}))
	defer srv.Close()

	store, _ := useTestKeyringStore(t)
	const refreshSecret = "tok-tray-never-expose"
	if err := store.Save(device.Credentials{
		DeviceID:     "dev-tray-1",
		RefreshToken: refreshSecret,
		ServerURL:    srv.URL,
		DeviceName:   "TRAY-PC",
	}); err != nil {
		t.Fatal(err)
	}
	stateDir := device.DefaultStateDir()

	host := &cliTestTrayHost{ready: make(chan trayHostHandle, 1)}
	prevOpenTrayHost := openTrayHost
	openTrayHost = func(bool) tray.Host { return host }
	t.Cleanup(func() { openTrayHost = prevOpenTrayHost })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- runTrayWithContext(ctx, []string{"--bind", fmt.Sprintf("42=%s", workDir)})
	}()

	var handle trayHostHandle
	select {
	case handle = <-host.ready:
	case <-time.After(3 * time.Second):
		t.Fatal("tray host did not start in time")
	}

	// 等待设备通道到达 connected 状态
	deadline := time.Now().Add(3 * time.Second)
	var snap tray.Snapshot
	for time.Now().Before(deadline) {
		snap = handle.hub.Snapshot()
		if snap.ConnectionState == device.StateConnected && snap.DashboardURL != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if snap.ConnectionState != device.StateConnected || snap.DashboardURL == "" {
		t.Fatalf("expected connected state and DashboardURL, got %+v", snap)
	}

	// 验证只读状态页 API 返回权威绑定且绝不含 refreshToken / sessionTicket
	resp, err := http.Get(snap.DashboardURL + "api/status")
	if err != nil {
		t.Fatalf("GET dashboard status: %v", err)
	}
	rawJSON, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if strings.Contains(string(rawJSON), refreshSecret) || strings.Contains(string(rawJSON), "tk-tray-secret") {
		t.Fatalf("dashboard API leaked secret: %s", rawJSON)
	}

	// 通过托盘菜单动作触发立即同步，验证真实复用 sync.Client.Pull 并推进本地游标
	menu := tray.BuildMenuModel(snap)
	var syncItem tray.MenuItem
	for _, it := range menu.Items {
		if it.Action == tray.ActionSyncNow {
			syncItem = it
			break
		}
	}
	if !syncItem.Enabled {
		t.Fatalf("SyncNow menu item should be enabled when connected with binding, got %+v", syncItem)
	}
	if err := handle.ctrl.HandleMenuAction(syncItem); err != nil {
		t.Fatalf("HandleMenuAction(SyncNow): %v", err)
	}
	handle.ctrl.WaitSync()

	// 等待文件写盘与游标刷新
	fileDeadline := time.Now().Add(3 * time.Second)
	syncedFile := filepath.Join(workDir, "tray-check.txt")
	for time.Now().Before(fileDeadline) {
		if b, readErr := os.ReadFile(syncedFile); readErr == nil && string(b) == "from-tray\n" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	content, err := os.ReadFile(syncedFile)
	if err != nil || string(content) != "from-tray\n" {
		t.Fatalf("expected synced file written via tray SyncNow, got content=%q err=%v", content, err)
	}
	if pullCount.Load() < 1 {
		t.Fatalf("expected sync.pull sent to server, got %d", pullCount.Load())
	}

	var afterSnap tray.Snapshot
	for time.Now().Before(fileDeadline) {
		afterSnap = handle.hub.Snapshot()
		if len(afterSnap.Bindings) == 1 && afterSnap.Bindings[0].Cursor == 11 && len(afterSnap.RecentSyncs) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(afterSnap.Bindings) != 1 || afterSnap.Bindings[0].Cursor != 11 {
		t.Fatalf("expected authoritative journal cursor=11 in tray snapshot, got %+v", afterSnap.Bindings)
	}

	// 运行期间目录锁必须生效
	if _, lockErr := dirlock.Acquire(stateDir, "dev-tray-1", workDir); !errors.Is(lockErr, dirlock.ErrDirectoryLocked) {
		t.Fatalf("expected directory lock held while tray is running, got %v", lockErr)
	}

	// 点击托盘退出菜单项：优雅退出并释放目录锁
	if err := handle.ctrl.HandleMenuAction(tray.MenuItem{Action: tray.ActionQuit, Enabled: true}); err != nil {
		t.Fatalf("HandleMenuAction(Quit): %v", err)
	}
	select {
	case runErr := <-errCh:
		if runErr != nil {
			t.Fatalf("runTrayWithContext returned error on quit: %v", runErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("runTrayWithContext did not exit after ActionQuit")
	}
	select {
	case <-wsClosed:
	case <-time.After(2 * time.Second):
		t.Fatal("server did not observe ws close after tray quit")
	}
	reacquired, err := dirlock.Acquire(stateDir, "dev-tray-1", workDir)
	if err != nil {
		t.Fatalf("directory lock not released after tray quit: %v", err)
	}
	_ = reacquired.Unlock()
}

func TestRunTrayRevokedClearsCredentialsAndExits(t *testing.T) {
	cfgRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)

	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_, _, _ = conn.ReadMessage()
		_ = conn.WriteMessage(websocket.CloseMessage,
			websocket.FormatCloseMessage(device.CloseDeviceRevoked, "revoked in tray test"))
	}))
	defer srv.Close()

	store, _ := useTestKeyringStore(t)
	if err := store.Save(device.Credentials{
		DeviceID:     "dev-tray-revoked",
		RefreshToken: "tok-rev",
		ServerURL:    srv.URL,
	}); err != nil {
		t.Fatal(err)
	}

	host := &cliTestTrayHost{ready: make(chan trayHostHandle, 1)}
	prev := openTrayHost
	openTrayHost = func(bool) tray.Host { return host }
	t.Cleanup(func() { openTrayHost = prev })

	err := runTrayWithContext(context.Background(), nil)
	if err == nil || !strings.Contains(err.Error(), "已被吊销") {
		t.Fatalf("expected revoked error from runTrayWithContext, got %v", err)
	}
	if exists, err := store.Exists(); err != nil || exists {
		t.Fatalf("revoked device credentials must be cleared, got (%v, %v)", exists, err)
	}
}

func TestRunTrayFailsClosedWhenUnpairedOrKeyringUnavailable(t *testing.T) {
	cfgRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)

	_, backend := useTestKeyringStore(t)
	err := runTrayWithContext(context.Background(), nil)
	if err == nil || !strings.Contains(err.Error(), "尚未配对") {
		t.Fatalf("expected unpaired error, got %v", err)
	}

	backend.getErr = errors.New("keyring locked")
	err = runTrayWithContext(context.Background(), nil)
	if !errors.Is(err, device.ErrCredentialStoreUnavailable) {
		t.Fatalf("expected ErrCredentialStoreUnavailable, got %v", err)
	}
}

func TestRunFlagTrayEnablesTrayAndDefaultRunStaysHeadless(t *testing.T) {
	cfgRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)

	srv, pingSeen, _ := newCliShutdownTestServer(t)
	store, _ := useTestKeyringStore(t)
	if err := store.Save(device.Credentials{
		DeviceID:     "dev-run-flag",
		RefreshToken: "tok-flag",
		ServerURL:    srv.URL,
		DeviceName:   "FLAG-PC",
	}); err != nil {
		t.Fatal(err)
	}

	var hostCalled atomic.Int32
	host := &cliTestTrayHost{ready: make(chan trayHostHandle, 1)}
	prev := openTrayHost
	openTrayHost = func(bool) tray.Host {
		hostCalled.Add(1)
		return host
	}
	t.Cleanup(func() { openTrayHost = prev })

	// 1. 默认 run 不加 --tray 必须保持 headless，绝不启动托盘宿主
	headlessCtx, headlessCancel := context.WithCancel(context.Background())
	headlessDone := make(chan error, 1)
	go func() {
		headlessDone <- runDaemonWithContext(headlessCtx, nil)
	}()
	select {
	case <-pingSeen:
	case <-time.After(3 * time.Second):
		t.Fatal("headless run did not connect in time")
	}
	headlessCancel()
	if err := <-headlessDone; err != nil {
		t.Fatalf("headless run returned error: %v", err)
	}
	if hostCalled.Load() != 0 {
		t.Fatalf("default headless run must not invoke openTrayHost, got %d", hostCalled.Load())
	}

	// 2. run --tray 启动托盘宿主并支持从托盘退出
	trayCtx, trayCancel := context.WithCancel(context.Background())
	defer trayCancel()
	trayDone := make(chan error, 1)
	go func() {
		trayDone <- runDaemonWithContext(trayCtx, []string{"--tray", "--open=false"})
	}()
	var handle trayHostHandle
	select {
	case handle = <-host.ready:
	case <-time.After(3 * time.Second):
		t.Fatal("run --tray did not start tray host")
	}
	if hostCalled.Load() != 1 {
		t.Fatalf("expected openTrayHost called once, got %d", hostCalled.Load())
	}
	if err := handle.ctrl.HandleMenuAction(tray.MenuItem{Action: tray.ActionQuit, Enabled: true}); err != nil {
		t.Fatalf("ActionQuit: %v", err)
	}
	if err := <-trayDone; err != nil {
		t.Fatalf("run --tray returned error: %v", err)
	}
}
