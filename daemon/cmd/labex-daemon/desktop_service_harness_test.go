package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
)

// testDeviceServer 是 device.Channel 对面的真实 WSS 服务端（不是生产替身）。
type testDeviceServer struct {
	srv    *httptest.Server
	hellos atomic.Int32
	pulls  atomic.Int32
	closed chan struct{}
}

func newTestDeviceServer(t *testing.T, pendingWorkspaces int) *testDeviceServer {
	t.Helper()
	d := &testDeviceServer{closed: make(chan struct{}, 8)}
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	d.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				select {
				case d.closed <- struct{}{}:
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
				d.hellos.Add(1)
				ack := fmt.Sprintf(`{"id":"ack","type":"auth.hello_ack","payload":{"session_ticket":"tk-never-leak","session_ttl_ms":60000,"heartbeat_interval_ms":30000,"pending_counts":%d,"pending_workspace_ids":["42"]}}`, pendingWorkspaces)
				_ = conn.WriteMessage(websocket.TextMessage, []byte(ack))
			case "sync.pull":
				d.pulls.Add(1)
			}
		}
	}))
	t.Cleanup(d.srv.Close)
	return d
}

// serviceHarness 是一个跑起来的 desktop-service 及其观测点。
type serviceHarness struct {
	stateDir string
	endpoint string
	store    *device.CredentialStore
	backend  *cliFakeBackend
	client   *desktop.Client
	service  *desktopService
	cancel   context.CancelFunc
	done     chan error
	// exited 由测试主动读取 done 后置位，cleanup 不再重复消费。
	exited bool
}

func startServiceHarness(t *testing.T, opts desktopServiceOptions) *serviceHarness {
	t.Helper()
	cfgRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)

	store, backend := useTestKeyringStore(t)
	if opts.store != nil {
		// 调用方自带替身时，必须用它的后端做观测，不能看似成功却盯着另一个 backend。
		store = opts.store
		backend = backendOfStore(t, store)
	} else {
		opts.store = store
	}
	if opts.interval <= 0 {
		opts.interval = 20 * time.Millisecond
	}
	h := &serviceHarness{
		stateDir: device.DefaultStateDir(),
		store:    opts.store,
		backend:  backend,
	}
	prev := opts.onService
	opts.onService = func(s *desktopService) {
		h.service = s
		if prev != nil {
			prev(s)
		}
	}
	h.endpoint = desktop.Endpoint(h.stateDir)
	h.client = desktop.NewClient(h.endpoint)

	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	h.done = make(chan error, 1)
	go func() { h.done <- runDesktopServiceWithOptions(ctx, nil, opts) }()

	t.Cleanup(func() {
		cancel()
		if h.exited {
			return
		}
		select {
		case err := <-h.done:
			if err != nil {
				t.Errorf("desktop-service 退出错误：%v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("desktop-service 未在测试收尾时退出")
		}
	})

	deadline := time.Now().Add(5 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		ctx, cancelStatus := context.WithTimeout(context.Background(), 200*time.Millisecond)
		_, lastErr = h.client.ServiceStatus(ctx)
		cancelStatus()
		if lastErr == nil {
			return h
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("desktop-service IPC 未就绪：%v", lastErr)
	return nil
}

// status 读取一次 IPC 状态。
func (h *serviceHarness) status(t *testing.T) desktop.ServiceStatus {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	status, err := h.client.ServiceStatus(ctx)
	if err != nil {
		t.Fatalf("ServiceStatus: %v", err)
	}
	return status
}

// waitState 等待连接态变成期望值（不约束 Paired）。
func (h *serviceHarness) waitState(t *testing.T, want string) desktop.ServiceStatus {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var last desktop.ServiceStatus
	for time.Now().Before(deadline) {
		last = h.status(t)
		if last.ConnectionState == want {
			return last
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("状态未变成 %q，最后一次：%+v", want, last)
	return last
}

// waitStatus 等待「连接态 + Paired」同时满足条件。
func (h *serviceHarness) waitStatus(t *testing.T, want string, paired bool) desktop.ServiceStatus {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var last desktop.ServiceStatus
	for time.Now().Before(deadline) {
		last = h.status(t)
		if last.ConnectionState == want && last.Paired == paired {
			return last
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("状态未变成 %q（paired=%v），最后一次：%+v", want, paired, last)
	return last
}

// startServiceHarnessWithStore 允许注入凭据读取钩子，用于验证 supervisor 生命周期。
func startServiceHarnessWithStore(t *testing.T, load func(*device.CredentialStore) (device.Credentials, error), store *device.CredentialStore) *serviceHarness {
	t.Helper()
	cfgRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)

	if store == nil {
		store, _ = useTestKeyringStore(t)
	} else {
		if backend, ok := store.Backend.(*cliFakeBackend); ok {
			prev := openCredentialStore
			openCredentialStore = func() *device.CredentialStore { return store }
			t.Cleanup(func() { openCredentialStore = prev })
			_ = backend
		}
	}

	h := &serviceHarness{
		stateDir: device.DefaultStateDir(),
		store:    store,
		backend:  backendOfStore(t, store),
	}
	opts := desktopServiceOptions{
		store:    store,
		interval: 20 * time.Millisecond,
		onService: func(s *desktopService) {
			h.service = s
			if load != nil {
				s.loadCredentials = func() (device.Credentials, error) { return load(store) }
			}
		},
	}
	h.endpoint = desktop.Endpoint(h.stateDir)
	h.client = desktop.NewClient(h.endpoint)

	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	h.done = make(chan error, 1)
	go func() { h.done <- runDesktopServiceWithOptions(ctx, nil, opts) }()

	t.Cleanup(func() {
		cancel()
		if h.exited {
			return
		}
		select {
		case err := <-h.done:
			if err != nil {
				t.Errorf("desktop-service 退出错误：%v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("desktop-service 未在测试收尾时退出")
		}
	})

	deadline := time.Now().Add(5 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		statusCtx, cancelStatus := context.WithTimeout(context.Background(), 200*time.Millisecond)
		_, lastErr = h.client.ServiceStatus(statusCtx)
		cancelStatus()
		if lastErr == nil {
			return h
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("desktop-service IPC 未就绪：%v", lastErr)
	return nil
}

// backendOfStore 取出替身 store 的假后端，供测试注入凭据库故障。
func backendOfStore(t *testing.T, store *device.CredentialStore) *cliFakeBackend {
	t.Helper()
	backend, ok := store.Backend.(*cliFakeBackend)
	if !ok {
		t.Fatalf("测试 store 必须使用 cliFakeBackend，实际 %T", store.Backend)
	}
	return backend
}

// shutdownByIPC 通过 IPC 请求 service 退出。
func (h *serviceHarness) shutdownByIPC() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return h.client.Shutdown(ctx)
}

func writeTestConfig(t *testing.T, stateDir string, bindings []device.Binding) {
	t.Helper()
	if err := device.SaveConfig(filepath.Join(stateDir, "config.json"), device.Config{Bindings: bindings}); err != nil {
		t.Fatalf("写测试配置：%v", err)
	}
}

func newTestWorkspace(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "workspace")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func saveTestCredentials(t *testing.T, store *device.CredentialStore, serverURL string) {
	t.Helper()
	if err := store.Save(device.Credentials{
		DeviceID:     "dev-service-1",
		RefreshToken: "tok-service-never-leak",
		ServerURL:    serverURL,
		DeviceName:   "SERVICE-PC",
	}); err != nil {
		t.Fatalf("写测试凭据：%v", err)
	}
}

// TestDesktopServiceStartsUnpairedWithIPCAvailable 验证无凭据时 service、
// IPC 与只读状态仍然可用，未配对是真实投影。
