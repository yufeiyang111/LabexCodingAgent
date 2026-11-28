package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/dirlock"
)

func newCliShutdownTestServer(t *testing.T) (*httptest.Server, <-chan struct{}, <-chan error) {
	t.Helper()
	pingSeen := make(chan struct{}, 8)
	wsClosed := make(chan error, 4)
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
				wsClosed <- err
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
					`{"id":"ack-1","type":"auth.hello_ack","payload":{"session_ticket":"tk-cli","session_ttl_ms":60000,"heartbeat_interval_ms":40,"pending_counts":0}}`))
			case "ping":
				select {
				case pingSeen <- struct{}{}:
				default:
				}
				_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"id":"p-1","type":"pong","payload":{}}`))
			}
		}
	}))
	t.Cleanup(srv.Close)
	return srv, pingSeen, wsClosed
}

// 验证 daemon 在已连接状态取消运行 context 后，能够优雅退出并立刻释放真实目录锁（AC-T-08）。
func TestRunDaemonGracefulShutdownReleasesDirectoryLock(t *testing.T) {
	cfgRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)

	workDir := filepath.Join(cfgRoot, "workspace")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}

	srv, pingSeen, wsClosed := newCliShutdownTestServer(t)

	deviceID := "dev-cli-shutdown-1"
	store, _ := useTestKeyringStore(t)
	if err := store.Save(device.Credentials{
		DeviceID:     deviceID,
		RefreshToken: "tok-shutdown",
		ServerURL:    srv.URL,
		DeviceName:   "HOST-SHUTDOWN",
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Clear(); err != nil {
			t.Errorf("clear temporary test keyring entry: %v", err)
		}
	})
	stateDir := device.DefaultStateDir()
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- runDaemonWithContext(ctx, []string{"--bind", fmt.Sprintf("42=%s", workDir)})
	}()

	// 收到第一条 heartbeat ping 说明：已握手上报在线、已持有 dirlock、已进入 readLoop 读阻塞。
	select {
	case <-pingSeen:
	case <-time.After(3 * time.Second):
		t.Fatal("daemon never reached connected heartbeat state")
	}

	// 运行期间同一 {device_id, canonical_dir} 必须处于锁定状态。
	if _, lockErr := dirlock.Acquire(stateDir, deviceID, workDir); !errors.Is(lockErr, dirlock.ErrDirectoryLocked) {
		t.Fatalf("expected ErrDirectoryLocked while daemon is running, got %v", lockErr)
	}

	// 取消运行 context，验证 CLI 优雅退出并触发 defer dirLocks.Unlock()。
	cancel()

	select {
	case runErr := <-errCh:
		if runErr != nil {
			t.Fatalf("runDaemonWithContext returned error on graceful shutdown: %v", runErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("runDaemonWithContext blocked after context cancellation while connected")
	}

	select {
	case <-wsClosed:
	case <-time.After(2 * time.Second):
		t.Fatal("server never observed websocket disconnect after CLI shutdown")
	}

	reacquired, err := dirlock.Acquire(stateDir, deviceID, workDir)
	if err != nil {
		t.Fatalf("expected directory lock to be released after graceful shutdown, got %v", err)
	}
	if err := reacquired.Unlock(); err != nil {
		t.Fatalf("unlock reacquired directory lock: %v", err)
	}
}
