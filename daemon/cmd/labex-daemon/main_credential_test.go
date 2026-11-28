package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/gorilla/websocket"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
)

type cliFakeBackend struct {
	mu       sync.Mutex
	entries  map[string]string
	probeErr error
	getErr   error
	delErr   error
}

func newCLIFakeBackend() *cliFakeBackend {
	return &cliFakeBackend{entries: make(map[string]string)}
}

func (b *cliFakeBackend) Get(service, account string) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.getErr != nil {
		return "", b.getErr
	}
	v, ok := b.entries[service+":"+account]
	if !ok {
		return "", device.ErrSecretNotFound
	}
	return v, nil
}

func (b *cliFakeBackend) Set(service, account, secret string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.entries[service+":"+account] = secret
	return nil
}

func (b *cliFakeBackend) Delete(service, account string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.delErr != nil {
		return b.delErr
	}
	k := service + ":" + account
	if _, ok := b.entries[k]; !ok {
		return device.ErrSecretNotFound
	}
	delete(b.entries, k)
	return nil
}

func (b *cliFakeBackend) Probe(service, account string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.probeErr != nil {
		return b.probeErr
	}
	return b.getErr
}

func (b *cliFakeBackend) Location(service, account string) string {
	return "CLI Test Keyring (" + service + ":" + account + ")"
}

func useTestKeyringStore(t *testing.T) (*device.CredentialStore, *cliFakeBackend) {
	t.Helper()
	backend := newCLIFakeBackend()
	store := &device.CredentialStore{
		Backend:    backend,
		LegacyPath: filepath.Join(t.TempDir(), "device.json"),
	}
	prev := openCredentialStore
	openCredentialStore = func() *device.CredentialStore { return store }
	t.Cleanup(func() { openCredentialStore = prev })
	return store, backend
}

func TestRunPairPreflightBlocksRegistrationBeforeHTTPRequest(t *testing.T) {
	_, backend := useTestKeyringStore(t)
	backend.probeErr = errors.New("org.freedesktop.DBus.Error.ServiceUnknown")

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{"code":0,"message":"ok","data":{"deviceId":"d1","refreshToken":"t1"}}`))
	}))
	defer srv.Close()

	err := runPair([]string{"--server", srv.URL, "--code", "ABCD-1234"})
	if !errors.Is(err, device.ErrCredentialStoreUnavailable) {
		t.Fatalf("want ErrCredentialStoreUnavailable, got %v", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("HTTP register must not be called when keyring preflight fails, got %d requests", hits.Load())
	}
}

func TestRunPairWritesKeyringWithoutPlaintextAndRedactsToken(t *testing.T) {
	cfgRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)
	store, _ := useTestKeyringStore(t)

	const secret = "tok-pair-secret-999"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":0,"message":"ok","data":{"deviceId":"dev-pair-1","refreshToken":"` + secret + `"}}`))
	}))
	defer srv.Close()

	out, err := captureStdout(t, func() error {
		return runPair([]string{"--server", srv.URL, "--code", "ABCD-1234"})
	})
	if err != nil {
		t.Fatalf("runPair: %v", err)
	}
	if !strings.Contains(out, "dev-pair-1") || strings.Contains(out, secret) {
		t.Fatalf("pair stdout missing deviceId or leaked secret:\n%s", out)
	}
	if _, statErr := os.Stat(store.LegacyFilePath()); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("pair must not create device.json, stat err=%v", statErr)
	}
	loaded, err := store.Load()
	if err != nil || loaded.RefreshToken != secret || loaded.DeviceID != "dev-pair-1" {
		t.Fatalf("saved keyring credentials mismatch: err=%v creds=%s", err, loaded.String())
	}
}

func TestRunStatusFailsClosedWhenKeyringUnavailable(t *testing.T) {
	_, backend := useTestKeyringStore(t)
	backend.getErr = errors.New("dbus unavailable")

	out, err := captureStdout(t, func() error { return runStatus(nil) })
	if !errors.Is(err, device.ErrCredentialStoreUnavailable) {
		t.Fatalf("runStatus must return ErrCredentialStoreUnavailable, got %v", err)
	}
	if strings.Contains(out, "未配对") {
		t.Fatalf("unavailable keyring must never report '未配对':\n%s", out)
	}
}

func TestRunUnpairSurfacesCredentialStoreDeleteFailure(t *testing.T) {
	_, backend := useTestKeyringStore(t)
	backend.delErr = errors.New("credential store delete denied")

	err := runUnpair(nil)
	if !errors.Is(err, device.ErrCredentialStoreUnavailable) {
		t.Fatalf("runUnpair must report keyring delete failure, got %v", err)
	}
}

func TestRunUnpairAndRevokedDaemonClearKeyring(t *testing.T) {
	cfgRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)
	store, backend := useTestKeyringStore(t)

	if err := store.Save(device.Credentials{
		DeviceID:     "dev-unpair",
		RefreshToken: "tok-unpair",
		ServerURL:    "http://127.0.0.1:1",
	}); err != nil {
		t.Fatal(err)
	}

	out, err := captureStdout(t, func() error { return runUnpair(nil) })
	if err != nil {
		t.Fatalf("runUnpair: %v", err)
	}
	if strings.Contains(out, "tok-unpair") {
		t.Fatalf("unpair leaked token:\n%s", out)
	}
	if exists, err := store.Exists(); err != nil || exists {
		t.Fatalf("Exists after unpair = (%v, %v), want (false, nil)", exists, err)
	}

	// 验证服务端主动吊销（4401）后，runDaemon 清空 OS 凭据库条目。
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/ws/device" {
			http.NotFound(w, r)
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_, _, _ = conn.ReadMessage()
		_ = conn.WriteMessage(websocket.CloseMessage,
			websocket.FormatCloseMessage(device.CloseDeviceRevoked, "revoked in test"))
	}))
	defer wsSrv.Close()

	if err := store.Save(device.Credentials{
		DeviceID:     "dev-revoke-clear-fails",
		RefreshToken: "tok-revoke-clear-fails",
		ServerURL:    wsSrv.URL,
	}); err != nil {
		t.Fatal(err)
	}
	backend.delErr = errors.New("credential store delete denied")
	err = runDaemon(nil)
	if err == nil || !strings.Contains(err.Error(), "清除本地凭据失败") || !strings.Contains(err.Error(), "手动删除") {
		t.Fatalf("revocation with keyring clear failure must be actionable, got %v", err)
	}
	if exists, err := store.Exists(); err != nil || !exists {
		t.Fatalf("credential entry should remain visible after failed delete, got (%v, %v)", exists, err)
	}
	backend.delErr = nil

	if err := store.Save(device.Credentials{
		DeviceID:     "dev-revoke",
		RefreshToken: "tok-revoke",
		ServerURL:    wsSrv.URL,
	}); err != nil {
		t.Fatal(err)
	}
	err = runDaemon(nil)
	if err == nil || !strings.Contains(err.Error(), "已被吊销") {
		t.Fatalf("want revoked terminal error from runDaemon, got %v", err)
	}
	if exists, err := store.Exists(); err != nil || exists {
		t.Fatalf("revoked device credentials must be removed from keyring, got (%v, %v)", exists, err)
	}
}
