package device

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// 凭据必须原子落盘：写到一半断电留下半个 JSON，下次启动会报"需要重新配对"，
// 用户会以为绑定丢了。
func TestCredentialStoreRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "device.json")
	store := &CredentialStore{Path: path}

	credentials := Credentials{
		DeviceID:     "dev-1",
		RefreshToken: "tok-abc",
		ServerURL:    "https://host",
		DeviceName:   "DESKTOP-1",
	}
	if err := store.Save(credentials); err != nil {
		t.Fatalf("Save: %v", err)
	}
	loaded, err := store.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded != credentials {
		t.Fatalf("round trip mismatch: %+v", loaded)
	}
}

func TestCredentialStoreMissingFileIsReported(t *testing.T) {
	store := &CredentialStore{Path: filepath.Join(t.TempDir(), "absent.json")}
	if _, err := store.Load(); err == nil {
		t.Fatal("missing file must not be silently treated as empty credentials")
	}
	if store.Exists() {
		t.Fatal("Exists must be false for a missing file")
	}
}

func TestCredentialStoreClearIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "device.json")
	store := &CredentialStore{Path: path}
	if err := store.Clear(); err != nil {
		t.Fatalf("Clear on missing file: %v", err)
	}
	if err := store.Save(Credentials{DeviceID: "d", RefreshToken: "t"}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := store.Clear(); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	if store.Exists() {
		t.Fatal("file must be gone after Clear")
	}
}

func TestCredentialStoreRejectsIncompleteFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "device.json")
	if err := os.WriteFile(path, []byte(`{"deviceId":"only-id"}`), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}
	store := &CredentialStore{Path: path}
	if _, err := store.Load(); err == nil {
		t.Fatal("incomplete credentials must fail loudly rather than yield an unusable device")
	}
}

// 凭据文件必须对同机其它用户不可读。
//
// 只在类 Unix 上有意义：Windows 的 os.Chmod 只能切换只读位，转不成 ACL。
// Windows 上的保护来自目录本身——%LOCALAPPDATA% 位于用户配置文件内，
// 标准用户无法读取其他用户的配置文件。这不是"跳过测试掩盖问题"，
// 而是两个平台用不同机制达到同一目标；S4 报告把它写在局限里。
func TestCredentialFileIsOwnerOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 无 POSIX 权限位；保护来自 %LOCALAPPDATA% 的用户配置文件 ACL")
	}
	path := filepath.Join(t.TempDir(), "device.json")
	store := &CredentialStore{Path: path}
	if err := store.Save(Credentials{DeviceID: "d", RefreshToken: "secret-token"}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if mode := info.Mode().Perm(); mode&0o077 != 0 {
		t.Fatalf("credential file mode %o grants access to others", mode)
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

// 配对码里的连字符与空格必须被接受：界面上显示的就是 ABCD-1234 这种形式。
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
		t.Fatalf("unexpected credentials %+v", credentials)
	}
	if credentials.ServerURL != server.URL {
		t.Fatalf("server url not recorded: %q", credentials.ServerURL)
	}
	if received.OS == "" || received.Hostname != "TESTHOST" {
		t.Fatalf("register body missing platform info: %+v", received)
	}
}

// 配对码被服务端拒绝时必须给出"重新生成"的原因，而不是"服务不可用"。
func TestPairDistinguishesRejectedCodeFromOutage(t *testing.T) {
	rejected := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = writer.Write([]byte(`{"code":-1102,"message":"配对码已过期，请在网页重新生成"}`))
	}))
	defer rejected.Close()

	client := &PairingClient{BaseURL: rejected.URL, Hostname: "H"}
	_, err := client.Pair(context.Background(), "ABCDEFGH")
	if err == nil || !containsErr(err, ErrPairCodeRejected) {
		t.Fatalf("want ErrPairCodeRejected, got %v", err)
	}

	broken := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer broken.Close()

	_, err = (&PairingClient{BaseURL: broken.URL, Hostname: "H"}).Pair(context.Background(), "ABCDEFGH")
	if err == nil || !containsErr(err, ErrPairingUnavailable) {
		t.Fatalf("want ErrPairingUnavailable, got %v", err)
	}
}

func TestPairRejectsWrongLengthCodeBeforeAnyRequest(t *testing.T) {
	client := &PairingClient{BaseURL: "http://127.0.0.1:1", Hostname: "H"}
	_, err := client.Pair(context.Background(), "SHORT")
	if err == nil || !containsErr(err, ErrPairCodeRejected) {
		t.Fatalf("want ErrPairCodeRejected for a short code, got %v", err)
	}
}

// 手工编辑过的凭据文件常带 UTF-8 BOM（Windows 编辑器、PowerShell Out-File）。
// 带 BOM 时必须仍然能读：encoding/json 会报 "invalid character 'ï'"，而用户看到的
// 会是"凭据文件损坏"——一个格式问题被报成数据丢失。
func TestCredentialStoreAcceptsBOM(t *testing.T) {
	path := filepath.Join(t.TempDir(), "device.json")
	body := `{"deviceId":"dev-1","refreshToken":"tok-1","serverUrl":"https://host"}`
	if err := os.WriteFile(path, append([]byte{0xEF, 0xBB, 0xBF}, []byte(body)...), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}
	store := &CredentialStore{Path: path}
	credentials, err := store.Load()
	if err != nil {
		t.Fatalf("Load with BOM: %v", err)
	}
	if credentials.DeviceID != "dev-1" {
		t.Fatalf("unexpected credentials %+v", credentials)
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

// containsErr 判定错误链上是否存在目标哨兵值。
//
// 用 errors.Is 而不是手工解包：classifyError 通过实现 Is 方法参与匹配，
// 而不是靠 Unwrap 暴露内层错误——它的 Error() 只输出服务端原话，
// 类别信息在 Is 里比对。
func containsErr(err error, target error) bool {
	return errors.Is(err, target)
}
