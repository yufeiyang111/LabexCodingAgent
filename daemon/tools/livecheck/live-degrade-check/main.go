// live-degrade-check 验证 S7 降级语义的服务端判据（FR-D-01/02/03）。
//
// 三个时刻必须给出不同的答案，而它们的区别正是前端选择执行主体的依据：
//   1. 没有已确认设备      → available=false, online=false（前端走浏览器）
//   2. 已配对但没连        → available=true,  online=false（前端必须让用户确认才降级）
//   3. 连上之后            → available=true,  online=true （前端可直接用 daemon）
//
// 第 2 与第 3 只差在线状态：把它们混成一个布尔，前端就无法区分
// "用户没装桌面端" 与 "装了但关机了"，而这两种情况该说的话完全不同。
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

type envelope struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

type availability struct {
	Available  bool   `json:"available"`
	Online     bool   `json:"online"`
	DeviceID   string `json:"deviceId"`
	DeviceName string `json:"deviceName"`
	Reason     string `json:"reason"`
}

func main() {
	base := flag.String("base", "http://127.0.0.1:8099", "backend root")
	token := flag.String("token", "", "user JWT")
	project := flag.Int("project", 290, "project id")
	flag.Parse()
	if *token == "" {
		fail("token is required")
	}
	api := &client{base: *base, token: *token}

	// 1. 没有设备
	first, err := api.availability(*project)
	if err != nil {
		fail("步骤 1 请求失败：" + err.Error())
	}
	if first.Available || first.Online {
		fail(fmt.Sprintf("步骤 1：没有已确认设备时应 available=false，实际 %+v", first))
	}
	fmt.Printf("1. 无已确认设备：available=false online=false（前端应走浏览器）\n")

	// 2. 配对 + 确认，但不连
	code, err := api.pairCode()
	if err != nil {
		fail("生成配对码：" + err.Error())
	}
	deviceID, refreshToken, err := api.register(code)
	if err != nil {
		fail("注册：" + err.Error())
	}
	if err := api.confirm(deviceID); err != nil {
		fail("确认：" + err.Error())
	}
	defer func() { _ = api.revoke(deviceID) }()

	second, err := api.availability(*project)
	if err != nil {
		fail("步骤 2 请求失败：" + err.Error())
	}
	if !second.Available {
		fail(fmt.Sprintf("步骤 2：设备已确认，available 应为 true，实际 %+v", second))
	}
	if second.Online {
		fail("步骤 2：还没建立连接，online 应为 false")
	}
	fmt.Printf("2. 已确认但未连接：available=true online=false（前端必须让用户确认才降级）\n")

	// 3. 连上
	conn, err := dial(*base, deviceID, refreshToken)
	if err != nil {
		fail("WSS 握手：" + err.Error())
	}
	defer conn.Close()
	time.Sleep(300 * time.Millisecond)

	third, err := api.availability(*project)
	if err != nil {
		fail("步骤 3 请求失败：" + err.Error())
	}
	if !third.Available || !third.Online {
		fail(fmt.Sprintf("步骤 3：已连接应 available=true online=true，实际 %+v", third))
	}
	fmt.Printf("3. 已连接：available=true online=true（前端可直接用 daemon）\n")

	// 4. 断开后回落
	conn.Close()
	time.Sleep(800 * time.Millisecond)
	fourth, err := api.availability(*project)
	if err != nil {
		fail("步骤 4 请求失败：" + err.Error())
	}
	if fourth.Online {
		fail("步骤 4：连接已断，online 应回落为 false（否则前端会一直以为设备在线）")
	}
	fmt.Printf("4. 断开连接：online 回落为 false\n")

	fmt.Println("通过：可用性与在线状态是两个独立事实，降级判据齐全。")
}

type client struct {
	base  string
	token string
}

func (c *client) do(method, path string, body any, out any) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	request, err := http.NewRequest(method, c.base+path, reader)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+c.token)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		return err
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("http %d: %s", response.StatusCode, truncate(string(raw), 200))
	}
	var parsed envelope
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return fmt.Errorf("decode: %w", err)
	}
	if parsed.Code != 0 {
		return fmt.Errorf("code=%d message=%s", parsed.Code, parsed.Message)
	}
	if out != nil {
		return json.Unmarshal(parsed.Data, out)
	}
	return nil
}

func (c *client) availability(projectID int) (availability, error) {
	var a availability
	err := c.do(http.MethodGet, fmt.Sprintf("/api/sync/%d/device-availability", projectID), nil, &a)
	return a, err
}

func (c *client) pairCode() (string, error) {
	var d struct {
		Code string `json:"code"`
	}
	err := c.do(http.MethodPost, "/api/devices/pair-code", map[string]any{}, &d)
	return d.Code, err
}

func (c *client) register(code string) (string, string, error) {
	var d struct {
		DeviceID     string `json:"deviceId"`
		RefreshToken string `json:"refreshToken"`
	}
	err := c.do(http.MethodPost, "/api/devices/register", map[string]any{
		"pairCode":          strings.ReplaceAll(code, "-", ""),
		"pubkeyFingerprint": "live-degrade-check",
		"os":                "windows",
		"hostname":          "live-degrade-check",
		"daemonVersion":     "0.7.0-s7",
	}, &d)
	return d.DeviceID, d.RefreshToken, err
}

func (c *client) confirm(deviceID string) error {
	return c.do(http.MethodPost, "/api/devices/"+deviceID+"/confirm", map[string]any{}, nil)
}

func (c *client) revoke(deviceID string) error {
	return c.do(http.MethodDelete, "/api/devices/"+deviceID, map[string]any{"reason": "live-degrade-check"}, nil)
}

func dial(base, deviceID, refreshToken string) (*websocket.Conn, error) {
	root := strings.TrimSuffix(base, "/")
	if strings.HasPrefix(root, "https://") {
		root = "wss://" + strings.TrimPrefix(root, "https://")
	} else {
		root = "ws://" + strings.TrimPrefix(root, "http://")
	}
	conn, _, err := websocket.DefaultDialer.Dial(root+"/api/ws/device", nil)
	if err != nil {
		return nil, err
	}
	hello := map[string]any{
		"id":   "hello_1",
		"type": "auth.hello",
		"ts":   time.Now().UnixMilli(),
		"payload": map[string]any{
			"device_id":        deviceID,
			"refresh_token":    refreshToken,
			"protocol_version": 1,
			"os":               "windows",
			"hostname":         "live-degrade-check",
			"daemon_version":   "0.7.0-s7",
			"capabilities":     []string{"sync"},
			"client_time":      time.Now().UnixMilli(),
		},
	}
	if err := conn.WriteJSON(hello); err != nil {
		conn.Close()
		return nil, err
	}
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	_, raw, err := conn.ReadMessage()
	if err != nil {
		conn.Close()
		return nil, err
	}
	var reply struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(raw, &reply); err != nil {
		conn.Close()
		return nil, err
	}
	if reply.Type != "auth.hello_ack" {
		conn.Close()
		return nil, fmt.Errorf("握手返回 %s：%s", reply.Type, truncate(string(raw), 200))
	}
	return conn, nil
}

func truncate(value string, max int) string {
	if len(value) <= max {
		return value
	}
	return value[:max] + "…"
}

func fail(message string) {
	fmt.Fprintln(os.Stderr, "live-degrade-check failed: "+message)
	os.Exit(1)
}
