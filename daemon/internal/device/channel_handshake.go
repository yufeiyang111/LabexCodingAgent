package device

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/gorilla/websocket"
)

// handshake 发 auth.hello 并等 hello_ack。
func (c *Channel) handshake(conn *websocket.Conn) error {
	hello := map[string]any{
		"id":   newMessageID(),
		"type": "auth.hello",
		"ts":   time.Now().UnixMilli(),
		"payload": map[string]any{
			"device_id":        c.config.Credentials.DeviceID,
			"refresh_token":    c.config.Credentials.RefreshToken,
			"protocol_version": protocolVersion,
			"os":               runtimeGOOS(),
			"hostname":         c.config.Credentials.DeviceName,
			"daemon_version":   EffectiveDaemonVersion(),
			"capabilities":     []string{"sync"},
			"client_time":      time.Now().UnixMilli(),
		},
	}
	if err := c.writeJSON(conn, hello); err != nil {
		return fmt.Errorf("send auth.hello: %w", err)
	}

	deadline := time.Now().Add(c.config.HandshakeTimeout)
	_ = conn.SetReadDeadline(deadline)
	defer conn.SetReadDeadline(time.Time{})

	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			// 握手期内服务端可能先发 auth.error 再关闭；关闭码能告诉我们原因。
			return classifyClose(err)
		}
		var envelope struct {
			Type    string          `json:"type"`
			Payload json.RawMessage `json:"payload"`
		}
		if err := json.Unmarshal(raw, &envelope); err != nil {
			continue
		}
		switch envelope.Type {
		case "auth.hello_ack":
			return c.applyHelloAck(envelope.Payload)
		case "auth.error":
			var authErr struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			}
			_ = json.Unmarshal(envelope.Payload, &authErr)
			return errorForAuthCode(authErr.Code, authErr.Message)
		default:
			// 握手期间收到其它类型：忽略，继续等 ack。
			continue
		}
	}
}

// applyHelloAck 记录 session ticket 并按需调整心跳间隔。
func (c *Channel) applyHelloAck(payload json.RawMessage) error {
	var ack struct {
		SessionTicket       string   `json:"session_ticket"`
		SessionTTLMS        int64    `json:"session_ttl_ms"`
		HeartbeatMS         int64    `json:"heartbeat_interval_ms"`
		PendingCounts       int      `json:"pending_counts"`
		PendingWorkspaceIDs []string `json:"pending_workspace_ids"`
	}
	if err := json.Unmarshal(payload, &ack); err != nil {
		return fmt.Errorf("decode hello_ack: %w", err)
	}
	if ack.SessionTicket == "" {
		return errors.New("hello_ack without session_ticket")
	}
	c.mu.Lock()
	c.sessionTicket = ack.SessionTicket
	c.pendingCounts = ack.PendingCounts
	c.pendingWorkspaceIDs = append([]string(nil), ack.PendingWorkspaceIDs...)
	c.mu.Unlock()

	// 心跳间隔取"服务端要求"与"客户端请求"中较小的那个。
	//
	// 服务端下发的是"你至少要这么久发一次，否则我判你离线"；
	// 但客户端可能想发得更勤（穿 NAT 保活、弱网探测）。更勤地发
	// 永远不会违反服务端的要求，只会多几个字节；而直接采用服务端的值
	// 会让"我想 500ms 一次"这类请求完全失效。
	if ack.HeartbeatMS > 0 {
		serverInterval := time.Duration(ack.HeartbeatMS) * time.Millisecond
		if serverInterval < c.config.HeartbeatInterval {
			c.config.HeartbeatInterval = serverInterval
		}
	}
	return nil
}
