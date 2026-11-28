// pairing.go 负责"把本机注册到账号下"这一步。
//
// 流程（规划 §4.7 次选流程）：
//
//	用户从网页抄一个 8 位码 → daemon 用它换 device_id + refresh_token → 落盘
//
// 之后 daemon 再也不需要配对码：它用 refresh_token 换 session ticket。
package device

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"time"
)

// 配对失败的原因。分开是因为用户要做的动作完全不同。
var (
	// ErrPairCodeRejected 码无效 / 过期 / 已使用——去网页重新生成。
	ErrPairCodeRejected = errors.New("pair code rejected")
	// ErrPairingUnavailable 网络或服务端不可用——稍后重试。
	ErrPairingUnavailable = errors.New("pairing endpoint unavailable")
)

// RegisterRequest 对应后端 POST /devices/register 的请求体。
type RegisterRequest struct {
	PairCode          string `json:"pairCode"`
	PubkeyFingerprint string `json:"pubkeyFingerprint"`
	OS                string `json:"os"`
	OSVersion         string `json:"osVersion"`
	Hostname          string `json:"hostname"`
	DaemonVersion     string `json:"daemonVersion"`
}

// RegisterResponse 是后端返回的注册结果。
//
// RefreshToken 只在这一次出现；服务端只存它的哈希，拿不回来。
type RegisterResponse struct {
	DeviceID     string `json:"deviceId"`
	RefreshToken string `json:"refreshToken"`
	Status       string `json:"status"`
	NextStep     string `json:"nextStep"`
}

// PairingClient 走 REST 完成首次注册。
type PairingClient struct {
	// BaseURL 是云端根地址，不含 /api，例如 https://labex.example.com。
	BaseURL string
	// HTTPClient 为空时用带 30 秒超时的默认客户端。
	HTTPClient *http.Client
	// Hostname 为空时取 os.Hostname()。
	Hostname string
}

func (c *PairingClient) client() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: 30 * time.Second}
}

// Pair 用配对码注册本机，返回凭据；调用方负责安全持久化。
// 配对码里的连字符与空格会被去掉，以兼容网页显示格式 ABCD-1234。
func (c *PairingClient) Pair(ctx context.Context, pairCode string) (Credentials, error) {
	normalized := strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(pairCode))
	if len(normalized) != 8 {
		return Credentials{}, fmt.Errorf("%w: 配对码应为 8 位，收到 %d 位", ErrPairCodeRejected, len(normalized))
	}
	hostname := c.Hostname
	if hostname == "" {
		hostname, _ = hostnameOrEmpty()
	}
	fingerprint, err := machineFingerprint(hostname, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return Credentials{}, err
	}
	body := RegisterRequest{
		PairCode:          normalized,
		PubkeyFingerprint: fingerprint,
		OS:                runtime.GOOS,
		OSVersion:         osVersion(),
		Hostname:          hostname,
		DaemonVersion:     EffectiveDaemonVersion(),
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return Credentials{}, fmt.Errorf("encode register request: %w", err)
	}

	url := strings.TrimRight(c.BaseURL, "/") + "/api/devices/register"
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(encoded))
	if err != nil {
		return Credentials{}, fmt.Errorf("build register request: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")

	response, err := c.client().Do(request)
	if err != nil {
		return Credentials{}, fmt.Errorf("%w: %v", ErrPairingUnavailable, err)
	}
	defer response.Body.Close()

	var envelope struct {
		Code    int              `json:"code"`
		Message string           `json:"message"`
		Data    RegisterResponse `json:"data"`
	}
	if err := json.NewDecoder(response.Body).Decode(&envelope); err != nil {
		return Credentials{}, fmt.Errorf("%w: decode response: %v", ErrPairingUnavailable, err)
	}
	if response.StatusCode != http.StatusOK {
		return Credentials{}, fmt.Errorf("%w: http %d", ErrPairingUnavailable, response.StatusCode)
	}
	// 业务码 -1102 = 配对码问题。它与"服务不可用"必须分开：
	// 前者重试再多次也没用，后者过一会儿就好了。
	if envelope.Code == -1102 {
		return Credentials{}, fmt.Errorf("%w: %s", ErrPairCodeRejected, envelope.Message)
	}
	if envelope.Code != 0 {
		return Credentials{}, fmt.Errorf("%w: %s", ErrPairingUnavailable, envelope.Message)
	}
	if envelope.Data.DeviceID == "" || envelope.Data.RefreshToken == "" {
		return Credentials{}, fmt.Errorf("%w: 注册响应缺少 deviceId 或 refreshToken", ErrPairingUnavailable)
	}
	return Credentials{
		DeviceID:     envelope.Data.DeviceID,
		RefreshToken: envelope.Data.RefreshToken,
		ServerURL:    c.BaseURL,
		DeviceName:   hostname,
	}, nil
}

// PairAndStore serializes local pairing with credential migration, verifies the
// keyring before registration, then persists and verifies the returned secret.
func (c *PairingClient) PairAndStore(ctx context.Context, pairCode string, store *CredentialStore) (Credentials, error) {
	credentialStoreMu.Lock()
	defer credentialStoreMu.Unlock()
	lock, err := store.acquireLock()
	if err != nil {
		return Credentials{}, err
	}
	defer lock.Unlock()
	if err := store.preflightLocked(); err != nil {
		return Credentials{}, store.unavailableWithLegacy(err)
	}
	credentials, err := c.Pair(ctx, pairCode)
	if err != nil {
		return Credentials{}, err
	}
	if err := store.saveVerifiedLocked(credentials); err != nil {
		return Credentials{}, err
	}
	if err := store.removeLegacyLocked(); err != nil {
		return Credentials{}, err
	}
	return credentials, nil
}

func hostnameOrEmpty() (string, error) {
	return osHostname()
}
