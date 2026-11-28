package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
)

func captureStdout(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	oldStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe stdout: %v", err)
	}
	os.Stdout = w
	runErr := fn()
	_ = w.Close()
	os.Stdout = oldStdout
	var buf bytes.Buffer
	_, _ = io.Copy(&buf, r)
	_ = r.Close()
	return buf.String(), runErr
}

func TestVersionInjectionConsistentAcrossCLIAndCloudHandshake(t *testing.T) {
	origMainVersion := version
	origDeviceVersion := device.DaemonVersion
	t.Cleanup(func() {
		version = origMainVersion
		device.DaemonVersion = origDeviceVersion
	})

	version = " v1.2.3-test "
	resolved := resolveVersion()
	if resolved != "v1.2.3-test" {
		t.Fatalf("resolveVersion() = %q, want v1.2.3-test", resolved)
	}
	device.DaemonVersion = resolved

	// 1. status 在未配对与已配对时都必须输出与 ldflags 一致的版本
	tempCfg := t.TempDir()
	t.Setenv("LOCALAPPDATA", tempCfg)
	t.Setenv("XDG_CONFIG_HOME", tempCfg)
	store, _ := useTestKeyringStore(t)

	out, err := captureStdout(t, func() error { return runStatus(nil) })
	if err != nil {
		t.Fatalf("runStatus unpaired: %v", err)
	}
	if !strings.Contains(out, "版本：v1.2.3-test") || !strings.Contains(out, "状态：未配对") {
		t.Fatalf("status output missing version or unpaired state:\n%s", out)
	}

	// 2. pair 与 WSS hello 上报给云端的版本必须与 CLI 一致
	var registeredVersion string
	var helloVersion string
	var mu sync.Mutex
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/devices/register":
			var req device.RegisterRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode register: %v", err)
				return
			}
			mu.Lock()
			registeredVersion = req.DaemonVersion
			mu.Unlock()
			_, _ = w.Write([]byte(`{"code":0,"message":"ok","data":{"deviceId":"dev-1","refreshToken":"tok-1","status":"pending"}}`))
		case "/api/ws/device":
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer conn.Close()
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var env struct {
				Payload map[string]any `json:"payload"`
			}
			_ = json.Unmarshal(raw, &env)
			mu.Lock()
			if v, ok := env.Payload["daemon_version"].(string); ok {
				helloVersion = v
			}
			mu.Unlock()
			_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"id":"a","type":"auth.hello_ack","payload":{"session_ticket":"tk","session_ttl_ms":5000}}`))
			time.Sleep(100 * time.Millisecond)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := &device.PairingClient{BaseURL: srv.URL, Hostname: "HOST-TEST"}
	creds, err := client.Pair(context.Background(), "ABCD-EFGH")
	if err != nil {
		t.Fatalf("Pair: %v", err)
	}
	if err := store.Save(creds); err != nil {
		t.Fatalf("save credentials: %v", err)
	}
	pairedOut, err := captureStdout(t, func() error { return runStatus(nil) })
	if err != nil {
		t.Fatalf("runStatus paired: %v", err)
	}
	if !strings.Contains(pairedOut, "版本：v1.2.3-test") || !strings.Contains(pairedOut, "状态：已配对") || !strings.Contains(pairedOut, "凭据存储：") {
		t.Fatalf("paired status output unexpected:\n%s", pairedOut)
	}
	if strings.Contains(pairedOut, "tok-1") || strings.Contains(pairedOut, "device.json") {
		t.Fatalf("paired status leaked token or legacy file path:\n%s", pairedOut)
	}
	if _, statErr := os.Stat(filepath.Join(tempCfg, "LabexAgent", "device.json")); !os.IsNotExist(statErr) {
		t.Fatalf("device.json must not be created: %v", statErr)
	}

	ch, err := device.NewChannel(device.ChannelConfig{
		ServerURL:   srv.URL,
		Credentials: creds,
	})
	if err != nil {
		t.Fatalf("NewChannel: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	_ = ch.Run(ctx)

	mu.Lock()
	defer mu.Unlock()
	if registeredVersion != "v1.2.3-test" {
		t.Fatalf("register daemonVersion = %q, want v1.2.3-test", registeredVersion)
	}
	if helloVersion != "v1.2.3-test" {
		t.Fatalf("auth.hello daemon_version = %q, want v1.2.3-test", helloVersion)
	}
}
