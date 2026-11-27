// live-device-check 验证整条设备通道：配对 → 确认 → 握手 → 心跳 → 吊销。
//
// 它打的是真实后端（含真实 MySQL），不是替身：配对码落库、状态机流转、
// WSS 握手、强制下线这些只有真服务才成立。替身测试在 internal/device 里，
// 两者不重复。
//
// 用法：
//
//	go run ./tools/livecheck/live-device-check -server http://127.0.0.1:8099 -jwt <userJwt>
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
)

type apiEnvelope[T any] struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    T      `json:"data"`
}

type pairCodeData struct {
	Code             string `json:"code"`
	ExpiresInSeconds int    `json:"expiresInSeconds"`
}

func main() {
	server := flag.String("server", "http://127.0.0.1:8099", "backend base url")
	jwt := flag.String("jwt", "", "user JWT for the Web-side calls")
	flag.Parse()
	if *jwt == "" {
		fail("jwt is required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	// ── 1. Web 生成配对码 ──
	pairCode, err := issuePairCode(ctx, *server, *jwt)
	if err != nil {
		fail("issue pair code: " + err.Error())
	}
	fmt.Printf("1. 配对码已生成：%s（%d 秒后过期）\n", pairCode.Code, pairCode.ExpiresInSeconds)

	// ── 2. daemon 用配对码注册 ──
	client := &device.PairingClient{BaseURL: *server, Hostname: "LIVE-TEST-HOST"}
	credentials, err := client.Pair(ctx, pairCode.Code)
	if err != nil {
		fail("pair: " + err.Error())
	}
	fmt.Printf("2. 注册成功：deviceId=%s status=%s\n", credentials.DeviceID, "pending")

	// ── 3. 未确认时握手必须被拒（DEVICE_PENDING_CONFIRM） ──
	pendingErr := handshakeOnce(ctx, *server, credentials, 3*time.Second)
	if pendingErr == nil {
		fail("pending device must not be able to complete the handshake")
	}
	if !strings.Contains(pendingErr.Error(), "pending") {
		fail("expected a pending-confirm rejection, got: " + pendingErr.Error())
	}
	fmt.Println("3. 未确认的握手被正确拒绝：", pendingErr.Error())

	// ── 4. Web 确认添加 ──
	if err := confirmDevice(ctx, *server, *jwt, credentials.DeviceID); err != nil {
		fail("confirm: " + err.Error())
	}
	fmt.Println("4. 设备已确认（pending → active）")

	// ── 5. 握手成功 + 心跳 ──
	channel, err := device.NewChannel(device.ChannelConfig{
		ServerURL:         *server,
		Credentials:       credentials,
		HeartbeatInterval: 500 * time.Millisecond,
		HandshakeTimeout:  5 * time.Second,
	})
	if err != nil {
		fail("new channel: " + err.Error())
	}
	runCtx, stopRun := context.WithCancel(context.Background())
	defer stopRun()
	go func() { _ = channel.Run(runCtx) }()

	if !waitFor(5*time.Second, func() bool { return channel.SessionTicket() != "" }) {
		fail("handshake did not produce a session ticket")
	}
	fmt.Printf("5. 握手成功，session ticket=%s…（仅内存）\n", short(channel.SessionTicket()))

	// 心跳：等服务端刷新 last_seen_at 后再查，确认它真的到了。
	before := lastSeen(ctx, *server, *jwt, credentials.DeviceID)
	time.Sleep(1500 * time.Millisecond)
	after := lastSeen(ctx, *server, *jwt, credentials.DeviceID)
	if !after.After(before) {
		fail(fmt.Sprintf("heartbeat did not refresh last_seen_at (%s → %s)", before, after))
	}
	fmt.Printf("6. 心跳生效：last_seen_at %s → %s\n",
		before.Format("15:04:05"), after.Format("15:04:05"))

	// ── 6. 吊销必须把在线连接踢掉 ──
	if err := revokeDevice(ctx, *server, *jwt, credentials.DeviceID); err != nil {
		fail("revoke: " + err.Error())
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if channel.SessionTicket() == "" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if channel.SessionTicket() != "" {
		fail("revoked device still holds a session ticket: the connection was not closed")
	}
	fmt.Println("7. 吊销生效：在线连接被服务端关闭，本地 ticket 已清空")

	// ── 7. 吊销后再握手必须失败 ──
	revokedErr := handshakeOnce(ctx, *server, credentials, 3*time.Second)
	if revokedErr == nil || !strings.Contains(revokedErr.Error(), "revoked") {
		fail("revoked device must be rejected on reconnect, got: " + fmt.Sprint(revokedErr))
	}
	fmt.Println("8. 吊销后的握手被拒绝：", revokedErr.Error())

	fmt.Println("\n通过：配对 → 待确认拒绝 → 确认 → 握手 → 心跳 → 吊销 全链路在真实后端上成立。")
}

// handshakeOnce 尝试握手一次，返回失败原因（成功返回 nil）。
//
// 判据是"有没有拿到 session ticket"，不是"Run 有没有返回错误"：
// Run 在 ctx 超时或 Stop 时返回 nil，而那次握手很可能根本没成功。
func handshakeOnce(ctx context.Context, server string, credentials device.Credentials, timeout time.Duration) error {
	var lastError error
	channel, err := device.NewChannel(device.ChannelConfig{
		ServerURL:        server,
		Credentials:      credentials,
		HandshakeTimeout: timeout,
		ReconnectMin:     time.Hour, // 不重连：这一次只想知道结果
		ReconnectMax:     time.Hour,
		OnStateChange: func(state, detail string) {
			if detail != "" {
				lastError = fmt.Errorf("%s: %s", state, detail)
			}
		},
	})
	if err != nil {
		return err
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout+2*time.Second)
	defer cancel()
	runErr := channel.Run(runCtx)
	channel.Stop()

	if channel.SessionTicket() != "" {
		return nil
	}
	if runErr != nil {
		return runErr
	}
	if lastError != nil {
		return lastError
	}
	return fmt.Errorf("handshake produced no session ticket within %s", timeout)
}

func issuePairCode(ctx context.Context, server, jwt string) (pairCodeData, error) {
	var data pairCodeData
	err := postJSON(ctx, server+"/api/devices/pair-code", jwt, nil, &data)
	return data, err
}

func confirmDevice(ctx context.Context, server, jwt, deviceID string) error {
	return postJSON(ctx, server+"/api/devices/"+deviceID+"/confirm", jwt, nil, nil)
}

func revokeDevice(ctx context.Context, server, jwt, deviceID string) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodDelete,
		server+"/api/devices/"+deviceID, strings.NewReader(`{"reason":"live-device-check"}`))
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+jwt)
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	return decodeEnvelope(response, nil)
}

func lastSeen(ctx context.Context, server, jwt, deviceID string) time.Time {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, server+"/api/devices", nil)
	if err != nil {
		return time.Time{}
	}
	request.Header.Set("Authorization", "Bearer "+jwt)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return time.Time{}
	}
	defer response.Body.Close()
	var devices []struct {
		DeviceID   string `json:"deviceId"`
		LastSeenAt string `json:"lastSeenAt"`
	}
	if err := decodeEnvelope(response, &devices); err != nil {
		return time.Time{}
	}
	for _, entry := range devices {
		if entry.DeviceID != deviceID || entry.LastSeenAt == "" {
			continue
		}
		parsed, parseErr := time.Parse("2006-01-02T15:04:05", entry.LastSeenAt)
		if parseErr != nil {
			return time.Time{}
		}
		return parsed
	}
	return time.Time{}
}

func postJSON(ctx context.Context, url, jwt string, body any, out any) error {
	var reader *bytes.Reader
	if body == nil {
		reader = bytes.NewReader([]byte("{}"))
	} else {
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, url, reader)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+jwt)
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	return decodeEnvelope(response, out)
}

func decodeEnvelope(response *http.Response, out any) error {
	var envelope apiEnvelope[json.RawMessage]
	if err := json.NewDecoder(response.Body).Decode(&envelope); err != nil {
		return fmt.Errorf("decode (http %d): %w", response.StatusCode, err)
	}
	if envelope.Code != 0 {
		return fmt.Errorf("api error %d: %s", envelope.Code, envelope.Message)
	}
	if out == nil || len(envelope.Data) == 0 {
		return nil
	}
	return json.Unmarshal(envelope.Data, out)
}

func waitFor(timeout time.Duration, predicate func() bool) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if predicate() {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}

func short(value string) string {
	if len(value) <= 8 {
		return value
	}
	return value[:8]
}

func fail(message string) {
	fmt.Fprintln(os.Stderr, "live-device-check failed: "+message)
	os.Exit(1)
}
