package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

func TestChannelTimeoutDetachesReconnectsAndAllowsRetry(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	var pulls atomic.Int32
	pullSeen := make(chan struct{}, 4)
	connected := make(chan struct{}, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var envelope struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(raw, &envelope) != nil {
				continue
			}
			switch envelope.Type {
			case "auth.hello":
				_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"id":"ack","type":"auth.hello_ack","payload":{"session_ticket":"tk","session_ttl_ms":60000,"heartbeat_interval_ms":30000,"pending_counts":0}}`))
			case "sync.pull":
				pull := pulls.Add(1)
				pullSeen <- struct{}{}
				if pull == 2 {
					pkg := []byte(`{"workspaceId":"42","projectId":42,"changeSets":[],"changedFiles":[]}`)
					batch := fmt.Sprintf(`{"id":"retry-batch","type":"sync.batch","payload":{"workspace_id":"42","batch_id":"retry","channel":"wss-single-frame","payload":%q}}`, base64.StdEncoding.EncodeToString(pkg))
					_ = conn.WriteMessage(websocket.TextMessage, []byte(batch))
				}
			}
		}
	}))
	defer srv.Close()

	hub := tray.NewStateHub(tray.AuthoritativeSources{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt, statusErr := materialize(ctx, materializeOptions{
		credentials: device.Credentials{DeviceID: "dev-timeout", RefreshToken: "token"},
		serverURL:   srv.URL,
		stateDir:    t.TempDir(),
		bindings:    []sync.Binding{{ProjectID: 42, LocalPath: t.TempDir()}},
		hub:         hub,
		onConnectionState: func(state, _ string) {
			if state == device.StateConnected {
				select {
				case connected <- struct{}{}:
				default:
				}
			}
		},
	})
	if statusErr != nil {
		t.Fatalf("materialize: %v", statusErr)
	}
	defer rt.close()
	rt.syncClient.ResponseTimeout = 20 * time.Millisecond
	channelDone := rt.start(nil)

	select {
	case <-connected:
	case <-time.After(5 * time.Second):
		t.Fatal("首次连接超时")
	}
	if err := rt.syncClient.Pull(ctx, "42"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-pullSeen:
	case <-time.After(3 * time.Second):
		t.Fatal("首次 pull 未抵达服务端")
	}
	// 等待默认 DropConnection 控制路径触发 Detach 并完成退避重连。
	select {
	case <-connected:
	case <-time.After(5 * time.Second):
		t.Fatal("超时后默认控制路径未完成断连并重连")
	}
	if snapshot := hub.Snapshot(); snapshot.Syncing {
		t.Fatalf("重连后仍有未释放活动：%+v", snapshot.ActiveSyncs)
	} else if len(snapshot.RecentSyncs) == 0 || snapshot.RecentSyncs[0].ErrorKind != string(sync.ErrorTimeout) {
		t.Fatalf("重连前须记录 timeout 错误投影：%+v", snapshot.RecentSyncs)
	}
	if got := pulls.Load(); got != 1 {
		t.Fatalf("旧 Channel 未收尾前出现额外 Pull：%d", got)
	}
	if err := rt.syncClient.Pull(ctx, "42"); err != nil {
		t.Fatalf("重连后的合法重试失败：%v", err)
	}
	select {
	case <-pullSeen:
	case <-time.After(3 * time.Second):
		t.Fatal("重试 pull 未抵达服务端")
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		snapshot := hub.Snapshot()
		if !snapshot.Syncing && len(snapshot.RecentSyncs) > 0 && snapshot.RecentSyncs[0].State == string(sync.PhaseCompleted) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("重试后未收到权威完成终态：%+v", snapshot)
		}
		time.Sleep(5 * time.Millisecond)
	}
	rt.close()
	<-channelDone
	if !errors.Is(rt.channelErr, nil) {
		t.Fatalf("关闭时 channel 不应报错，实际：%v", rt.channelErr)
	}
}
