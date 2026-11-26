package device

import (
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// 这一组测的是"连接层的离线判定"：配置校验、URL 推导、退避封顶、关闭码映射。
//
// 与 channel_test.go 分开：那里需要真实 WebSocket 服务端来验证握手时序，
// 这里是纯函数断言，不建连接。混在一起会让"改一个纯函数"也去启动服务端。
func TestChannelRejectsIncompleteConfig(t *testing.T) {
	if _, err := NewChannel(ChannelConfig{ServerURL: "http://x"}); err == nil {
		t.Fatal("missing credentials must be rejected")
	}
	if _, err := NewChannel(ChannelConfig{
		Credentials: Credentials{DeviceID: "d", RefreshToken: "t"},
	}); err == nil {
		t.Fatal("missing server url must be rejected")
	}
}

func TestWebsocketURLDerivation(t *testing.T) {
	cases := map[string]string{
		"https://host":          "wss://host/api/ws/device",
		"https://host/":         "wss://host/api/ws/device",
		"http://127.0.0.1:8080": "ws://127.0.0.1:8080/api/ws/device",
		"https://host///":       "wss://host/api/ws/device",
	}
	for input, want := range cases {
		if got := websocketURL(input); got != want {
			t.Fatalf("%q → %q, want %q", input, got, want)
		}
	}
}

// 退避必须封顶：不封顶的话一次长时间断网会让下次重连等上几小时。
func TestNextBackoffIsCapped(t *testing.T) {
	current := time.Second
	maximum := 60 * time.Second
	for index := 0; index < 20; index++ {
		current = nextBackoff(current, maximum)
		if current > maximum+maximum/4+time.Second {
			t.Fatalf("backoff %v exceeded cap %v", current, maximum)
		}
	}
	if current < maximum {
		t.Fatalf("backoff should reach the cap, got %v", current)
	}
}

func TestClassifyCloseMapsCodes(t *testing.T) {
	cases := []struct {
		code   int
		target error
	}{
		{CloseDeviceRevoked, ErrDeviceRevoked},
		{CloseProtocolOutOfRange, ErrProtocolOutOfRange},
		{ClosePendingConfirm, ErrPendingConfirm},
	}
	for _, testCase := range cases {
		err := classifyClose(&websocket.CloseError{Code: testCase.code, Text: "x"})
		if !containsErr(err, testCase.target) {
			t.Fatalf("code %d → %v, want %v", testCase.code, err, testCase.target)
		}
	}
	if err := classifyClose(&websocket.CloseError{Code: CloseSuperseded, Text: "x"}); err == nil {
		t.Fatal("superseded must still be an error (to trigger retry)")
	}
	if !strings.Contains(classifyClose(&websocket.CloseError{Code: 1006}).Error(), "1006") {
		t.Fatal("unknown close code should be preserved in the message")
	}
}
