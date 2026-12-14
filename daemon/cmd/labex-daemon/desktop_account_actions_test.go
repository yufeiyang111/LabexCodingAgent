package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/account"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

type memoryAccountBackend struct {
	mu      sync.Mutex
	entries map[string]string
}

func (m *memoryAccountBackend) Get(service, acc string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.entries[service+"\x00"+acc]
	if !ok {
		return "", device.ErrSecretNotFound
	}
	return v, nil
}

func (m *memoryAccountBackend) Set(service, acc, secret string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.entries[service+"\x00"+acc] = secret
	return nil
}

func (m *memoryAccountBackend) Delete(service, acc string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := service + "\x00" + acc
	if _, ok := m.entries[k]; !ok {
		return device.ErrSecretNotFound
	}
	delete(m.entries, k)
	return nil
}

func (m *memoryAccountBackend) Probe(string, string) error    { return nil }
func (m *memoryAccountBackend) Location(s, a string) string { return s + ":" + a }

func TestDesktopServiceAccountUsesDeviceServerURLWithoutOverwritingDeviceCreds(t *testing.T) {
	const testToken = "hdr.eyJleHAiOjE5OTk5OTk5OTl9.sig_daemon_secret"
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/auth/login":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"token":    testToken,
					"userInfo": map[string]any{"userId": 5, "username": "stu5", "displayName": "Stu Five"},
				},
			})
		case "/api/auth/userinfo":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"userId": 5, "username": "stu5", "displayName": "Stu Five"},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer cloud.Close()

	stateDir := t.TempDir()
	backend := &memoryAccountBackend{entries: map[string]string{}}
	store := &device.CredentialStore{Backend: backend, LegacyPath: stateDir + "/legacy-device.json"}
	if err := store.Save(device.Credentials{
		DeviceID:     "dev-9",
		RefreshToken: "refresh-token-keep",
		ServerURL:    cloud.URL,
		DeviceName:   "MY-PC",
	}); err != nil {
		t.Fatalf("store.Save: %v", err)
	}

	svc := newDesktopService(store, stateDir, nil, 0)
	// 不传 ServerURL，应自动沿用设备已配对的 cloud.URL
	res, actionErr := svc.uiAccountLogin(context.Background(), tray.AccountLoginRequest{
		Username: "stu5",
		Password: "pw",
	})
	if actionErr != nil {
		t.Fatalf("uiAccountLogin error: %+v", actionErr)
	}
	if !res.LoggedIn || res.Username != "stu5" || res.ServerURL != cloud.URL {
		t.Fatalf("unexpected account login result: %+v", res)
	}
	raw, _ := json.Marshal(res)
	if strings.Contains(string(raw), testToken) {
		t.Fatalf("account response leaked token")
	}

	// 设备凭据必须完好无损，与 user-session 各自独立
	creds, err := store.Load()
	if err != nil || creds.DeviceID != "dev-9" || creds.RefreshToken != "refresh-token-keep" {
		t.Fatalf("device credentials disturbed: err=%v creds=%#v", err, creds)
	}

	// 启动校验在已有凭据下保持已登录
	svcRestart := newDesktopService(store, stateDir, nil, 0)
	svcRestart.verifyAccountOnStartup(context.Background())
	after, errAfter := svcRestart.uiAccountState(context.Background())
	if errAfter != nil || !after.LoggedIn || after.UserID != 5 {
		t.Fatalf("expected startup verify keep loggedIn: err=%+v st=%+v", errAfter, after)
	}
}

func TestDesktopServiceAccountDefaultServerURLFallbackAndEnvOverride(t *testing.T) {
	stateDir := t.TempDir()
	backend := &memoryAccountBackend{entries: map[string]string{}}
	store := &device.CredentialStore{Backend: backend, LegacyPath: stateDir + "/legacy-device.json"}

	svc := newDesktopService(store, stateDir, nil, 0)
	if got := svc.resolveAccountServerURL(""); got != account.DefaultCloudServerURL {
		t.Fatalf("未配对且无环境变量时应回落默认云端地址 %q，实际 %q", account.DefaultCloudServerURL, got)
	}

	t.Setenv(account.ServerURLEnv, "http://127.0.0.1:8080")
	if got := svc.resolveAccountServerURL(""); got != "http://127.0.0.1:8080" {
		t.Fatalf("环境变量 %s 应覆盖默认云端地址，实际 %q", account.ServerURLEnv, got)
	}

	// 未登录状态视图也必须带上 defaultServerUrl，便于界面隐藏网址输入直接登录。
	st := svc.toAccountStateResult(account.State{LoggedIn: false})
	if st.DefaultServerURL != "http://127.0.0.1:8080" || st.ServerURL != "" {
		t.Fatalf("未登录状态投影异常：%+v", st)
	}
}
