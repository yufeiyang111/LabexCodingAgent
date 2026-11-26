// harness.go 封装 live-multi-device-check 所需的 REST 与真实 WSS 设备连接原语。
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	daemonsync "github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync"
)

type apiClient struct {
	base  string
	token string
}

type deviceInfo struct {
	DeviceID string `json:"deviceId"`
	Online   bool   `json:"online"`
	Status   string `json:"status"`
}

type triggerOutcome struct {
	Queued     bool   `json:"queued"`
	InProgress bool   `json:"inProgress"`
	DeviceID   string `json:"deviceId"`
	Phase      string `json:"phase"`
}

func (c *apiClient) do(method, path string, body any, out any) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, c.base+path, reader)
	if err != nil {
		return err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("http %d: %s", resp.StatusCode, truncate(string(raw), 200))
	}
	var env struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("decode: %w", err)
	}
	if env.Code != 0 {
		return fmt.Errorf("code=%d message=%s", env.Code, env.Message)
	}
	if out != nil {
		return json.Unmarshal(env.Data, out)
	}
	return nil
}

func (c *apiClient) registerAndConfirm(label string) (string, string, error) {
	var pair struct {
		Code string `json:"code"`
	}
	if err := c.do(http.MethodPost, "/api/devices/pair-code", map[string]any{}, &pair); err != nil {
		return "", "", fmt.Errorf("pair-code: %w", err)
	}
	var reg struct {
		DeviceID     string `json:"deviceId"`
		RefreshToken string `json:"refreshToken"`
	}
	err := c.do(http.MethodPost, "/api/devices/register", map[string]any{
		"pairCode":          strings.ReplaceAll(pair.Code, "-", ""),
		"pubkeyFingerprint": "live-multi-" + label,
		"os":                "windows",
		"hostname":          "live-multi-" + label,
		"daemonVersion":     "0.8.0-s8",
	}, &reg)
	if err != nil {
		return "", "", fmt.Errorf("register %s: %w", label, err)
	}
	if err := c.do(http.MethodPost, "/api/devices/"+reg.DeviceID+"/confirm", map[string]any{}, nil); err != nil {
		return "", "", fmt.Errorf("confirm %s: %w", label, err)
	}
	return reg.DeviceID, reg.RefreshToken, nil
}

func (c *apiClient) revoke(deviceID string) error {
	return c.do(http.MethodDelete, "/api/devices/"+deviceID, map[string]any{"reason": "live-multi-device-check"}, nil)
}

func (c *apiClient) listDevices() ([]deviceInfo, error) {
	var devices []deviceInfo
	err := c.do(http.MethodGet, "/api/devices", nil, &devices)
	return devices, err
}

func (c *apiClient) trigger(projectID int) (triggerOutcome, error) {
	var out triggerOutcome
	err := c.do(http.MethodPost, fmt.Sprintf("/api/sync/%d/pull", projectID), map[string]any{}, &out)
	return out, err
}

func (c *apiClient) status(projectID int) (map[string]any, error) {
	var data map[string]any
	err := c.do(http.MethodGet, fmt.Sprintf("/api/sync/%d/status", projectID), nil, &data)
	return data, err
}

func dialDevice(baseURL, deviceID, refreshToken, hostname string) (*websocket.Conn, int, error) {
	conn, _, err := websocket.DefaultDialer.Dial(wsBase(baseURL)+"/api/ws/device", nil)
	if err != nil {
		return nil, 0, err
	}
	hello := map[string]any{
		"id":   "hello_" + hostname,
		"type": "auth.hello",
		"ts":   time.Now().UnixMilli(),
		"payload": map[string]any{
			"device_id":        deviceID,
			"refresh_token":    refreshToken,
			"protocol_version": 1,
			"os":               "windows",
			"hostname":         hostname,
			"daemon_version":   "0.8.0-s8",
			"capabilities":     []string{"sync"},
			"client_time":      time.Now().UnixMilli(),
		},
	}
	if err := conn.WriteJSON(hello); err != nil {
		conn.Close()
		return nil, 0, err
	}
	_, raw, err := conn.ReadMessage()
	if err != nil {
		conn.Close()
		return nil, 0, err
	}
	var env struct {
		Type    string `json:"type"`
		Payload struct {
			PendingCounts int `json:"pending_counts"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		conn.Close()
		return nil, 0, err
	}
	if env.Type != "auth.hello_ack" {
		conn.Close()
		return nil, 0, fmt.Errorf("握手返回 %s：%s", env.Type, truncate(string(raw), 300))
	}
	return conn, env.Payload.PendingCounts, nil
}

type wsSender struct {
	conn *websocket.Conn
	mu   sync.Mutex
	sent map[string]int
}

func (s *wsSender) Send(messageType string, payload any) error {
	s.mu.Lock()
	if s.sent == nil {
		s.sent = map[string]int{}
	}
	s.sent[messageType]++
	s.mu.Unlock()
	return s.conn.WriteJSON(map[string]any{
		"id":      fmt.Sprintf("multi_%d", time.Now().UnixNano()),
		"type":    messageType,
		"ts":      time.Now().UnixMilli(),
		"payload": payload,
	})
}

func (s *wsSender) count(messageType string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sent[messageType]
}

type inbound struct {
	Type    string
	Payload json.RawMessage
}

type wsReader struct {
	messages chan inbound
	failure  chan error
}

func startReader(conn *websocket.Conn) *wsReader {
	r := &wsReader{messages: make(chan inbound, 64), failure: make(chan error, 1)}
	go func() {
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				r.failure <- err
				close(r.messages)
				return
			}
			var env struct {
				Type    string          `json:"type"`
				Payload json.RawMessage `json:"payload"`
			}
			if err := json.Unmarshal(raw, &env); err != nil {
				continue
			}
			r.messages <- inbound{Type: env.Type, Payload: env.Payload}
		}
	}()
	return r
}

func (r *wsReader) next(timeout time.Duration) (*inbound, error) {
	select {
	case msg, ok := <-r.messages:
		if !ok {
			return nil, <-r.failure
		}
		return &msg, nil
	case <-time.After(timeout):
		return nil, nil
	}
}

func (r *wsReader) waitFor(messageType string, timeout time.Duration) (*inbound, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		msg, err := r.next(time.Until(deadline))
		if err != nil {
			return nil, err
		}
		if msg == nil {
			break
		}
		if msg.Type == messageType {
			return msg, nil
		}
	}
	return nil, fmt.Errorf("%s 超时未到达", messageType)
}

func (r *wsReader) expectNoNotify(window time.Duration) error {
	deadline := time.Now().Add(window)
	for time.Now().Before(deadline) {
		msg, err := r.next(time.Until(deadline))
		if err != nil {
			return err
		}
		if msg == nil {
			return nil
		}
		if msg.Type == "sync.notify" {
			return fmt.Errorf("未选中设备不应收到 sync.notify")
		}
	}
	return nil
}

func pumpIdle(r *wsReader, client *daemonsync.Client, idleWindow, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		msg, err := r.next(idleWindow)
		if err != nil {
			return err
		}
		if msg == nil {
			return nil
		}
		if err := client.HandleMessage(nil, msg.Type, msg.Payload); err != nil {
			return fmt.Errorf("%s: %w", msg.Type, err)
		}
	}
	return fmt.Errorf("同步在 %s 内未收敛", timeout)
}

func waitDeviceOnline(api *apiClient, deviceID string, want bool, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		devices, err := api.listDevices()
		if err != nil {
			return err
		}
		for _, d := range devices {
			if d.DeviceID == deviceID && d.Online == want {
				return nil
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("设备 %s 在线状态未在 %s 内变为 %v", deviceID, timeout, want)
}

func wsBase(raw string) string {
	trimmed := strings.TrimSuffix(raw, "/")
	if strings.HasPrefix(trimmed, "https://") {
		return "wss://" + strings.TrimPrefix(trimmed, "https://")
	}
	return "ws://" + strings.TrimPrefix(trimmed, "http://")
}

func truncate(value string, max int) string {
	if len(value) <= max {
		return value
	}
	return value[:max] + "…"
}

func fail(message string) {
	fmt.Fprintln(os.Stderr, "live-multi-device-check failed: "+message)
	os.Exit(1)
}
