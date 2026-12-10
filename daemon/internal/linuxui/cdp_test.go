package linuxui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestParseDevToolsActivePort(t *testing.T) {
	port, wsPath, err := ParseDevToolsActivePort("41923\n/devtools/browser/abc-123\n")
	if err != nil {
		t.Fatalf("ParseDevToolsActivePort: %v", err)
	}
	if port != 41923 || wsPath != "/devtools/browser/abc-123" {
		t.Fatalf("unexpected parse result: port=%d path=%q", port, wsPath)
	}

	for _, bad := range []string{
		"",
		"41923\n",
		"0\n/devtools/browser/abc\n",
		"70000\n/devtools/browser/abc\n",
		"not-a-port\n/devtools/browser/abc\n",
		"41923\ndevtools/browser/no-slash\n",
	} {
		if _, _, err := ParseDevToolsActivePort(bad); err == nil {
			t.Fatalf("expected ParseDevToolsActivePort to reject %q", bad)
		}
	}
}

func TestWaitForDevToolsActivePortExitsImmediatelyOnProcessExit(t *testing.T) {
	profileDir := t.TempDir()
	procDone := make(chan struct{})
	close(procDone)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	_, _, err := WaitForDevToolsActivePort(ctx, profileDir, procDone)
	if !errors.Is(err, errBrowserExitedEarly) {
		t.Fatalf("expected errBrowserExitedEarly, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("WaitForDevToolsActivePort waited too long after process exit: %v", elapsed)
	}

	// Valid file becomes readable as soon as Chromium flushes it.
	procAlive := make(chan struct{})
	defer close(procAlive)
	portFile := filepath.Join(profileDir, "DevToolsActivePort")
	go func() {
		time.Sleep(30 * time.Millisecond)
		_ = os.WriteFile(portFile, []byte("45555\n/devtools/browser/live\n"), 0o600)
	}()
	port, wsPath, err := WaitForDevToolsActivePort(ctx, profileDir, procAlive)
	if err != nil || port != 45555 || wsPath != "/devtools/browser/live" {
		t.Fatalf("WaitForDevToolsActivePort = (%d, %q, %v)", port, wsPath, err)
	}
}

func TestDialCDPConnRoundTripEventDispatchAndNoProxy(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("ALL_PROXY", "http://127.0.0.1:1")

	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/devtools/browser/test" {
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
				return
			}
			var req struct {
				ID        int64  `json:"id"`
				Method    string `json:"method"`
				SessionID string `json:"sessionId"`
			}
			if json.Unmarshal(raw, &req) != nil {
				continue
			}
			if req.Method == "Target.getTargets" {
				_ = conn.WriteJSON(map[string]any{
					"id":     req.ID,
					"result": map[string]any{"targetInfos": []map[string]any{{"targetId": "t1", "type": "page"}}},
				})
				_ = conn.WriteJSON(map[string]any{
					"method":    "Fetch.requestPaused",
					"sessionId": "sess-1",
					"params":    map[string]any{"requestId": "req-1", "request": map[string]any{"url": "https://evil.example/"}},
				})
			} else if req.Method == "Browser.failMe" {
				_ = conn.WriteJSON(map[string]any{
					"id":    req.ID,
					"error": map[string]any{"code": -32601, "message": "not found"},
				})
			}
		}
	}))
	defer srv.Close()

	addrParts := strings.Split(strings.TrimPrefix(srv.URL, "http://"), ":")
	if len(addrParts) != 2 {
		t.Fatalf("unexpected srv.URL %q", srv.URL)
	}
	port := 0
	for _, ch := range addrParts[1] {
		port = port*10 + int(ch-'0')
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, err := DialCDP(ctx, port, "/devtools/browser/test")
	if err != nil {
		t.Fatalf("DialCDP: %v", err)
	}
	defer func() { _ = conn.Close() }()

	var out struct {
		TargetInfos []struct {
			TargetID string `json:"targetId"`
			Type     string `json:"type"`
		} `json:"targetInfos"`
	}
	if err := conn.Call(ctx, "", "Target.getTargets", nil, &out); err != nil {
		t.Fatalf("Call Target.getTargets: %v", err)
	}
	if len(out.TargetInfos) != 1 || out.TargetInfos[0].TargetID != "t1" {
		t.Fatalf("unexpected targetInfos: %+v", out.TargetInfos)
	}

	select {
	case ev := <-conn.Events():
		if ev.Method != "Fetch.requestPaused" || ev.SessionID != "sess-1" {
			t.Fatalf("unexpected event: %#v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for CDP event")
	}

	if err := conn.Call(ctx, "", "Browser.failMe", nil, nil); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("expected CDP error response, got %v", err)
	}

	_ = conn.Close()
	select {
	case <-conn.Closed():
	case <-time.After(2 * time.Second):
		t.Fatal("Closed() channel did not close after Close()")
	}
}
