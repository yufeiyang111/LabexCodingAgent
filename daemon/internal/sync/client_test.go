// client_test.go 消息分发的测试。
package sync

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/applier"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/journal"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/transport"
)

// fakeSender 记录 daemon 发出的消息，并按需注入错误。
type fakeSender struct {
	mu       sync.Mutex
	messages []sentMessage
	err      error
}

type sentMessage struct {
	Type    string
	Payload map[string]any
}

func (f *fakeSender) Send(messageType string, payload any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	var body map[string]any
	raw, marshalErr := json.Marshal(payload)
	if marshalErr != nil {
		return marshalErr
	}
	_ = json.Unmarshal(raw, &body)
	f.messages = append(f.messages, sentMessage{Type: messageType, Payload: body})
	return nil
}

func (f *fakeSender) types() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.messages))
	for _, message := range f.messages {
		out = append(out, message.Type)
	}
	return out
}

func (f *fakeSender) lastOf(messageType string) (map[string]any, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for index := len(f.messages) - 1; index >= 0; index-- {
		if f.messages[index].Type == messageType {
			return f.messages[index].Payload, true
		}
	}
	return nil, false
}

func (f *fakeSender) messagesFor(messageType string) []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]map[string]any, 0)
	for _, message := range f.messages {
		if message.Type == messageType {
			out = append(out, message.Payload)
		}
	}
	return out
}

func (f *fakeSender) countOf(messageType string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	count := 0
	for _, message := range f.messages {
		if message.Type == messageType {
			count++
		}
	}
	return count
}

func newTestClient(t *testing.T, policy string) (*Client, *fakeSender, string) {
	t.Helper()
	root, stateDir := newWorkspaceFixture(t)
	engine := NewEngine(applier.DefaultLimits(), transport.DefaultTransportLimits())
	client := NewClient(engine, stateDir, []Binding{{ProjectID: 42, LocalPath: root, Policy: policy}})
	sender := &fakeSender{}
	client.Attach(sender)
	return client, sender, root
}

// packageJSON 构造一份单帧包（服务端 SyncBatchPackage 的线格式）。
func packageJSON(t *testing.T, afterCursor int64, files []WireFileEntry) []byte {
	t.Helper()
	pkg := map[string]any{
		"workspaceId":         "42",
		"projectId":           42,
		"afterChangeSetId":    afterCursor,
		"changeSets":          []any{},
		"changedFiles":        []any{},
		"hasMore":             false,
		"hasMoreChangedFiles": false,
	}
	if len(files) > 0 {
		pkg["changeSets"] = []any{map[string]any{
			"changeSetId": afterCursor,
			"taskId":      nil,
			"status":      "applied",
			"updateTime":  "2026-11-24T10:00:00",
			"files":       files,
		}}
	}
	raw, err := json.Marshal(pkg)
	if err != nil {
		t.Fatalf("marshal package: %v", err)
	}
	return raw
}

func singleFrameEnvelope(t *testing.T, payload []byte, hasMore bool) json.RawMessage {
	t.Helper()
	envelope := map[string]any{
		"workspace_id":  "42",
		"batch_id":      "cs1-100",
		"channel":       "wss-single-frame",
		"payload_bytes": len(payload),
		"package_hash":  "",
		"has_more":      hasMore,
		"next_cursor":   map[string]any{"after_change_set_id": 1, "tail_update_time": "2026-11-24T10:00:00", "tail_change_id": ""},
		"payload":       base64.StdEncoding.EncodeToString(payload),
	}
	raw, err := json.Marshal(envelope)
	if err != nil {
		t.Fatalf("marshal envelope: %v", err)
	}
	return raw
}

// TestNotifySendsPullWithJournalCursor sync.notify 必须带本地游标发 sync.pull 并透传 trigger。
func TestNotifySendsPullWithJournalCursor(t *testing.T) {
	client, sender, _ := newTestClient(t, applier.PolicyStrict)
	ctx := context.Background()

	notify, _ := json.Marshal(map[string]any{"workspace_id": "42", "latest_cursor": 9, "trigger": "auto"})
	if err := client.HandleMessage(ctx, "sync.notify", notify); err != nil {
		t.Fatalf("HandleMessage: %v", err)
	}
	pull, ok := sender.lastOf("sync.pull")
	if !ok {
		t.Fatalf("应发出 sync.pull，实际发出 %v", sender.types())
	}
	if pull["workspace_id"] != "42" {
		t.Fatalf("workspace_id = %v", pull["workspace_id"])
	}
	if pull["trigger"] != "auto" {
		t.Fatalf("trigger = %v，期望 auto", pull["trigger"])
	}
	// 全新目录的游标是 0：首次同步必须走全量（AC-F-01）。
	if pull["from_cursor"] != float64(0) {
		t.Fatalf("from_cursor = %v，期望 0", pull["from_cursor"])
	}
}

// TestSingleFrameBatchAppliesAndReports 单帧包：写盘 + 回报 applied_cursor。
func TestSingleFrameBatchAppliesAndReports(t *testing.T) {
	client, sender, root := newTestClient(t, applier.PolicyStrict)
	ctx := context.Background()

	files := []WireFileEntry{{
		ChangeID: "c1", ChangeSetID: 1, RelativePath: "src/app.js", ChangeType: "create",
		BeforeExisted: false, AfterExisted: true, AfterContent: journal.StringPtr("console.log(1)\n"),
	}}
	if err := client.HandleMessage(ctx, "sync.batch",
		singleFrameEnvelope(t, packageJSON(t, 1, files), false)); err != nil {
		t.Fatalf("HandleMessage: %v", err)
	}

	assertFile(t, filepath.Join(root, "src", "app.js"), "console.log(1)\n")
	applied, ok := sender.lastOf("sync.applied")
	if !ok {
		t.Fatalf("应回报 sync.applied，实际发出 %v", sender.types())
	}
	if applied["applied_cursor"] != float64(1) {
		t.Fatalf("applied_cursor = %v，期望 1", applied["applied_cursor"])
	}
}

// TestHasMoreTriggersFollowUpPull 还有下一页时必须自动续拉。
//
// 没有这条行为，一次 sync.notify 只推进一页（默认 50 个 change-set），
// 而云端不会因为"还有没下发的"再发一次通知——大项目的本地目录会永远
// 停在 50 个 change-set 之前，而网页显示"已同步"。
func TestHasMoreTriggersFollowUpPull(t *testing.T) {
	client, sender, _ := newTestClient(t, applier.PolicyStrict)
	ctx := context.Background()

	files := []WireFileEntry{{
		ChangeID: "c1", ChangeSetID: 1, RelativePath: "a.txt", ChangeType: "create",
		BeforeExisted: false, AfterExisted: true, AfterContent: journal.StringPtr("a\n"),
	}}
	if err := client.HandleMessage(ctx, "sync.batch",
		singleFrameEnvelope(t, packageJSON(t, 1, files), true)); err != nil {
		t.Fatalf("HandleMessage: %v", err)
	}

	pulls := 0
	for _, messageType := range sender.types() {
		if messageType == "sync.pull" {
			pulls++
		}
	}
	if pulls != 1 {
		t.Fatalf("has_more=true 时应续拉一次，实际 %d 次（发出 %v）", pulls, sender.types())
	}
	// 续拉的游标必须是刚应用的 1，而不是 0——否则会重放同一页，无限循环。
	pull, _ := sender.lastOf("sync.pull")
	if pull["from_cursor"] != float64(1) {
		t.Fatalf("续拉 from_cursor = %v，期望 1", pull["from_cursor"])
	}
}

// TestChunkedBatchAppliesAfterAllChunks 分片通道：收齐后应用。
func TestChunkedBatchAppliesAfterAllChunks(t *testing.T) {
	client, sender, root := newTestClient(t, applier.PolicyStrict)
	ctx := context.Background()

	payload := packageJSON(t, 2, []WireFileEntry{{
		ChangeID: "c1", ChangeSetID: 2, RelativePath: "big.txt", ChangeType: "create",
		BeforeExisted: false, AfterExisted: true, AfterContent: journal.StringPtr(strings.Repeat("x", 500000)),
	}})
	frames := splitForTest(t, "42", "cs2-5000", payload)

	head, _ := json.Marshal(map[string]any{
		"workspace_id":  "42",
		"batch_id":      "cs2-5000",
		"channel":       "wss-chunked",
		"payload_bytes": len(payload),
		"total_chunks":  len(frames),
		"has_more":      false,
		"next_cursor":   map[string]any{"after_change_set_id": 2, "tail_update_time": "", "tail_change_id": ""},
	})
	if err := client.HandleMessage(ctx, "sync.batch", head); err != nil {
		t.Fatalf("信封: %v", err)
	}
	// 乱序投递，模拟真实网络。
	for index := len(frames) - 1; index >= 0; index-- {
		raw, _ := json.Marshal(frames[index])
		if err := client.HandleMessage(ctx, "sync.batch.chunk", raw); err != nil {
			t.Fatalf("分片 %d: %v", index, err)
		}
	}

	content, err := os.ReadFile(filepath.Join(root, "big.txt"))
	if err != nil {
		t.Fatalf("文件未写入：%v（发出 %v）", err, sender.types())
	}
	if len(content) != 500000 {
		t.Fatalf("文件长度 = %d，期望 500000", len(content))
	}
	if _, ok := sender.lastOf("sync.applied"); !ok {
		t.Fatalf("应回报 sync.applied，实际发出 %v", sender.types())
	}
}

// TestChunkWithoutEnvelopeRequestsResend 提前到达的分片要 ack 缺片，而不是静默丢弃。
func TestChunkWithoutEnvelopeRequestsResend(t *testing.T) {
	client, sender, _ := newTestClient(t, applier.PolicyStrict)
	frame := transport.ChunkFrame{WorkspaceID: "42", BatchID: "unknown", Seq: 0, Total: 3,
		Data: base64.StdEncoding.EncodeToString([]byte("x")), Checksum: "00000000"}
	raw, _ := json.Marshal(frame)

	if err := client.HandleMessage(context.Background(), "sync.batch.chunk", raw); err != nil {
		t.Fatalf("HandleMessage: %v", err)
	}
	ack, ok := sender.lastOf("sync.batch.ack")
	if !ok {
		t.Fatalf("应回 sync.batch.ack，实际发出 %v", sender.types())
	}
	missing, _ := ack["missing_seqs"].([]any)
	if len(missing) != 3 {
		t.Fatalf("missing_seqs = %v，期望 3 个", missing)
	}
}

// TestDetachDropsInFlightBatches 断连必须清空在途批次。
//
// 不清空的后果：重连后同一 batch_id 的新分片会拼进旧槽位，
// total 相同、内容来自两轮，最后整包哈希失败——错误指向"内容被改过"，
// 而真正的原因是上一次连接残留的缓冲。
func TestDetachDropsInFlightBatches(t *testing.T) {
	client, _, _ := newTestClient(t, applier.PolicyStrict)
	head, _ := json.Marshal(map[string]any{
		"workspace_id": "42", "batch_id": "cs9-1", "channel": "wss-chunked",
		"payload_bytes": 10, "total_chunks": 2,
	})
	if err := client.HandleMessage(context.Background(), "sync.batch", head); err != nil {
		t.Fatalf("信封: %v", err)
	}
	client.mu.Lock()
	before := len(client.channels)
	client.mu.Unlock()
	if before != 1 {
		t.Fatalf("在途批次 = %d，期望 1", before)
	}
	client.Detach()
	client.mu.Lock()
	after := len(client.channels)
	client.mu.Unlock()
	if after != 0 {
		t.Fatalf("断连后仍在跟踪 %d 个批次", after)
	}
}

// TestUnboundWorkspaceIsRejected 未绑定的 workspace 必须显式失败。
func TestUnboundWorkspaceIsRejected(t *testing.T) {
	client, _, _ := newTestClient(t, applier.PolicyStrict)
	notify, _ := json.Marshal(map[string]any{"workspace_id": "777"})
	err := client.HandleMessage(context.Background(), "sync.notify", notify)
	if err == nil {
		t.Fatal("未绑定的 workspace 应返回错误，而不是悄悄选一个目录写进去")
	}
	if !strings.Contains(err.Error(), "未绑定") {
		t.Fatalf("错误信息应说明未绑定：%v", err)
	}
}

// TestSendFailureIsReported 连接不可用时回报必须失败，而不是静默丢弃。
func TestSendFailureIsReported(t *testing.T) {
	client, sender, _ := newTestClient(t, applier.PolicyStrict)
	sender.err = errors.New("connection reset")
	notify, _ := json.Marshal(map[string]any{"workspace_id": "42"})
	if err := client.HandleMessage(context.Background(), "sync.notify", notify); err == nil {
		t.Fatal("发送失败应返回错误")
	}
}
