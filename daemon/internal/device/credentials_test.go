package device

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// fakeSecretBackend 是仅用于单元测试的凭据库内存替身，禁止放在生产代码中。
type fakeSecretBackend struct {
	mu       sync.Mutex
	entries  map[string]string
	getErr   error
	setErr   error
	delErr   error
	probeErr error
	// getHook 可用于模拟读取被篡改或写入后回读校验失败等场景。
	getHook func(service, account string, raw string, exists bool) (string, error)
}

func newFakeSecretBackend() *fakeSecretBackend {
	return &fakeSecretBackend{entries: make(map[string]string)}
}

func (f *fakeSecretBackend) key(service, account string) string {
	return service + ":" + account
}

func (f *fakeSecretBackend) Get(service, account string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.getErr != nil {
		return "", f.getErr
	}
	val, ok := f.entries[f.key(service, account)]
	if f.getHook != nil {
		return f.getHook(service, account, val, ok)
	}
	if !ok {
		return "", ErrSecretNotFound
	}
	return val, nil
}

func (f *fakeSecretBackend) Set(service, account, secret string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.setErr != nil {
		return f.setErr
	}
	if len(secret) > maxCredentialBlobBytes {
		return fmt.Errorf("%w: got %d bytes", errCredentialTooBig, len(secret))
	}
	f.entries[f.key(service, account)] = secret
	return nil
}

func (f *fakeSecretBackend) Delete(service, account string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.delErr != nil {
		return f.delErr
	}
	k := f.key(service, account)
	if _, ok := f.entries[k]; !ok {
		return ErrSecretNotFound
	}
	delete(f.entries, k)
	return nil
}

func (f *fakeSecretBackend) Probe(service, account string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.probeErr != nil {
		return f.probeErr
	}
	if f.getErr != nil {
		return f.getErr
	}
	_, ok := f.entries[f.key(service, account)]
	if ok {
		return nil
	}
	return credentialProbeResult(ErrSecretNotFound)
}

func (f *fakeSecretBackend) Location(service, account string) string {
	return fmt.Sprintf("Test Keyring (%s:%s)", service, account)
}

func newTestStore(t *testing.T, backend SecretBackend) (*CredentialStore, string) {
	t.Helper()
	legacyPath := filepath.Join(t.TempDir(), "device.json")
	return &CredentialStore{
		LegacyPath: legacyPath,
		Backend:    backend,
	}, legacyPath
}

func TestCredentialStoreRoundTripDoesNotWritePlaintextFile(t *testing.T) {
	backend := newFakeSecretBackend()
	store, legacyPath := newTestStore(t, backend)

	credentials := Credentials{
		DeviceID:     "dev-1",
		RefreshToken: "tok-secret-abc",
		ServerURL:    "https://host",
		DeviceName:   "DESKTOP-1",
	}
	if err := store.Save(credentials); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if _, err := os.Stat(legacyPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Save must not create plaintext %s, stat err=%v", legacyPath, err)
	}

	exists, err := store.Exists()
	if err != nil || !exists {
		t.Fatalf("Exists = (%v, %v), want (true, nil)", exists, err)
	}
	loaded, err := store.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded != credentials {
		t.Fatalf("round trip mismatch: got device=%s", loaded.DeviceID)
	}
}

func TestCredentialStoreMissingEntryReportsNotPaired(t *testing.T) {
	backend := newFakeSecretBackend()
	store, _ := newTestStore(t, backend)

	if _, err := store.Load(); !errors.Is(err, ErrNoCredentials) {
		t.Fatalf("want ErrNoCredentials, got %v", err)
	}
	exists, err := store.Exists()
	if err != nil || exists {
		t.Fatalf("Exists = (%v, %v), want (false, nil)", exists, err)
	}
}

func TestCredentialStorePreflightAcceptsExistingProbeAccount(t *testing.T) {
	backend := newFakeSecretBackend()
	backend.entries[backend.key(DefaultCredentialService, credentialProbeAccount)] = "existing probe entry"
	store, _ := newTestStore(t, backend)
	if err := store.Preflight(); err != nil {
		t.Fatalf("existing probe key proves keyring reachable: %v", err)
	}
}

func TestCredentialStoreUnavailableFailsClosed(t *testing.T) {
	backend := newFakeSecretBackend()
	backendErr := errors.New("dbus: couldn't determine address of session bus")
	backend.getErr = backendErr
	backend.probeErr = backendErr
	backend.setErr = backendErr
	backend.delErr = backendErr

	store, _ := newTestStore(t, backend)

	if err := store.Preflight(); !errors.Is(err, ErrCredentialStoreUnavailable) {
		t.Fatalf("Preflight want ErrCredentialStoreUnavailable, got %v", err)
	}
	if _, err := store.Load(); !errors.Is(err, ErrCredentialStoreUnavailable) || errors.Is(err, ErrNoCredentials) {
		t.Fatalf("Load must fail closed with ErrCredentialStoreUnavailable, got %v", err)
	}
	exists, err := store.Exists()
	if exists || !errors.Is(err, ErrCredentialStoreUnavailable) {
		t.Fatalf("Exists must surface unavailable error rather than false/nil, got (%v, %v)", exists, err)
	}
	if err := store.Save(Credentials{DeviceID: "d", RefreshToken: "t"}); !errors.Is(err, ErrCredentialStoreUnavailable) {
		t.Fatalf("Save want ErrCredentialStoreUnavailable, got %v", err)
	}
	if err := store.Clear(); !errors.Is(err, ErrCredentialStoreUnavailable) {
		t.Fatalf("Clear want ErrCredentialStoreUnavailable, got %v", err)
	}
}

func TestCredentialStoreClearIsIdempotentAndRemovesLegacyFile(t *testing.T) {
	backend := newFakeSecretBackend()
	store, legacyPath := newTestStore(t, backend)

	if err := store.Clear(); err != nil {
		t.Fatalf("Clear on empty store: %v", err)
	}
	if err := store.Save(Credentials{DeviceID: "d", RefreshToken: "tok-clear-test"}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := os.WriteFile(legacyPath, []byte(`{"deviceId":"old","refreshToken":"old-tok"}`), 0o600); err != nil {
		t.Fatalf("seed legacy: %v", err)
	}
	if err := store.Clear(); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	exists, err := store.Exists()
	if err != nil || exists {
		t.Fatalf("Exists after Clear = (%v, %v), want (false, nil)", exists, err)
	}
	if _, statErr := os.Stat(legacyPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("legacy file must be removed by Clear, stat err=%v", statErr)
	}
	if err := store.Clear(); err != nil {
		t.Fatalf("second Clear must stay idempotent: %v", err)
	}
}

func TestCredentialStoreRejectsIncompleteCredentialsAndRedactsToken(t *testing.T) {
	backend := newFakeSecretBackend()
	store, _ := newTestStore(t, backend)

	const secret = "super-secret-refresh-token-xyz"
	if err := store.Save(Credentials{DeviceID: "", RefreshToken: secret}); err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("Save must fail without leaking token, got %v", err)
	}

	creds := Credentials{DeviceID: "dev-1", RefreshToken: secret, ServerURL: "https://host", DeviceName: "PC"}
	for _, formatted := range []string{fmt.Sprintf("%v", creds), fmt.Sprintf("%+v", creds), fmt.Sprintf("%#v", creds)} {
		if strings.Contains(formatted, secret) {
			t.Fatalf("Credentials formatting leaked refresh token: %s", formatted)
		}
	}
	for _, formatted := range []string{fmt.Sprintf("%v", store), fmt.Sprintf("%+v", store), fmt.Sprintf("%#v", store)} {
		if strings.Contains(formatted, secret) {
			t.Fatalf("CredentialStore formatting leaked refresh token: %s", formatted)
		}
	}

	// 后端存了损坏/缺失 deviceId 的条目时，Load 报错且绝不泄露 secret 文本。
	backend.entries[backend.key(DefaultCredentialService, DefaultCredentialAccount)] = `{"deviceId":"","refreshToken":"` + secret + `"}`
	if _, err := store.Load(); err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("Load on incomplete keyring entry must error without leaking token, got %v", err)
	}
}

func TestConfigLoadMissingFileYieldsDefaults(t *testing.T) {
	config, err := LoadConfig(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if config.AutoSync || len(config.Bindings) != 0 {
		t.Fatalf("expected zero-value defaults, got %+v", config)
	}
}

func TestConfigRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	want := Config{
		ServerURL: "https://host",
		AutoSync:  true,
		Bindings:  []Binding{{ProjectID: 42, LocalPath: `D:\work\proj`}},
	}
	if err := SaveConfig(path, want); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	got, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if got.ServerURL != want.ServerURL || got.AutoSync != want.AutoSync || len(got.Bindings) != 1 {
		t.Fatalf("round trip mismatch: %+v", got)
	}
	if got.Bindings[0].LocalPath != want.Bindings[0].LocalPath {
		t.Fatalf("path mangled: %q", got.Bindings[0].LocalPath)
	}
}

func TestConfigAcceptsBOM(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	body := `{"serverUrl":"https://host","autoSync":true}`
	if err := os.WriteFile(path, append([]byte{0xEF, 0xBB, 0xBF}, []byte(body)...), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}
	config, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig with BOM: %v", err)
	}
	if config.ServerURL != "https://host" || !config.AutoSync {
		t.Fatalf("unexpected config %+v", config)
	}
}

func TestPairAcceptsFormattedCode(t *testing.T) {
	var received RegisterRequest
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/api/devices/register" {
			t.Errorf("unexpected path %s", request.URL.Path)
		}
		if err := json.NewDecoder(request.Body).Decode(&received); err != nil {
			t.Errorf("decode: %v", err)
		}
		_, _ = writer.Write([]byte(`{"code":0,"message":"ok","data":{` +
			`"deviceId":"dev-1","refreshToken":"tok-1","status":"pending"}}`))
	}))
	defer server.Close()

	client := &PairingClient{BaseURL: server.URL, Hostname: "TESTHOST"}
	credentials, err := client.Pair(context.Background(), "ab cd-efgh")
	if err != nil {
		t.Fatalf("Pair: %v", err)
	}
	if received.PairCode != "ABCDEFGH" {
		t.Fatalf("pair code normalization failed: got %q", received.PairCode)
	}
	if credentials.DeviceID != "dev-1" || credentials.RefreshToken != "tok-1" {
		t.Fatalf("unexpected credentials %s", credentials.String())
	}
	if credentials.ServerURL != server.URL {
		t.Fatalf("server url not recorded: %q", credentials.ServerURL)
	}
	if received.OS == "" || received.Hostname != "TESTHOST" {
		t.Fatalf("register body missing platform info: %+v", received)
	}
}

func TestPairDistinguishesRejectedCodeFromOutage(t *testing.T) {
	rejected := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = writer.Write([]byte(`{"code":-1102,"message":"配对码已过期，请在网页重新生成"}`))
	}))
	defer rejected.Close()

	client := &PairingClient{BaseURL: rejected.URL, Hostname: "H"}
	_, err := client.Pair(context.Background(), "ABCDEFGH")
	if err == nil || !errors.Is(err, ErrPairCodeRejected) {
		t.Fatalf("want ErrPairCodeRejected, got %v", err)
	}

	broken := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer broken.Close()

	_, err = (&PairingClient{BaseURL: broken.URL, Hostname: "H"}).Pair(context.Background(), "ABCDEFGH")
	if err == nil || !errors.Is(err, ErrPairingUnavailable) {
		t.Fatalf("want ErrPairingUnavailable, got %v", err)
	}
}

func TestPairRejectsWrongLengthCodeBeforeAnyRequest(t *testing.T) {
	client := &PairingClient{BaseURL: "http://127.0.0.1:1", Hostname: "H"}
	_, err := client.Pair(context.Background(), "SHORT")
	if err == nil || !errors.Is(err, ErrPairCodeRejected) {
		t.Fatalf("want ErrPairCodeRejected for a short code, got %v", err)
	}
}

// containsErr 判定错误链上是否存在目标哨兵值。
func containsErr(err error, target error) bool {
	return errors.Is(err, target)
}
