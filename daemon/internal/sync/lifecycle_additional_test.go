package sync

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/applier"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/journal"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/transport"
)

type failWorkspaceSender struct {
	fakeSender
	workspaceID string
}

func (s *failWorkspaceSender) Send(messageType string, payload any) error {
	if messageType == "sync.pull" {
		body, _ := json.Marshal(payload)
		var request struct {
			WorkspaceID string `json:"workspace_id"`
		}
		_ = json.Unmarshal(body, &request)
		if request.WorkspaceID == s.workspaceID {
			return errors.New("workspace pull failed")
		}
	}
	return s.fakeSender.Send(messageType, payload)
}

func TestPullAllSingleFailureIsNotReportedAsSuccess(t *testing.T) {
	client := NewClient(NewEngine(applier.DefaultLimits(), transport.DefaultTransportLimits()), t.TempDir(), []Binding{
		{ProjectID: 1, LocalPath: t.TempDir()}, {ProjectID: 2, LocalPath: t.TempDir()},
	})
	sender := &failWorkspaceSender{workspaceID: "2"}
	client.Attach(sender)
	if err := client.PullAll(context.Background()); err == nil {
		t.Fatal("单项 pull 失败必须返回错误，不能报告全部成功")
	}
	if sender.countOf("sync.pull") != 1 {
		t.Fatalf("只允许实际启动成功的项目：%v", sender.types())
	}
	if err := client.Pull(context.Background(), "2"); err == nil {
		t.Fatal("失败项在修复 sender 前仍应真实失败")
	}
	client.Detach()
}

func TestChunkHeaderTimeoutAndImmediateDetachKeepFailure(t *testing.T) {
	client, _, _ := newTestClient(t, "")
	recorder := &lifecycleRecorder{}
	client.Observer = recorder
	var callback func()
	client.afterFunc = func(_ time.Duration, fn func()) timer {
		callback = fn
		return newControllableTimer()
	}
	if err := client.Pull(context.Background(), "42"); err != nil {
		t.Fatal(err)
	}
	if callback == nil {
		t.Fatal("Pull 后必须设置响应超时")
	}
	head, _ := json.Marshal(map[string]any{
		"workspace_id": "42", "batch_id": "missing", "channel": "wss-chunked", "total_chunks": 2,
	})
	if err := client.HandleMessage(context.Background(), "sync.batch", head); err != nil {
		t.Fatal(err)
	}
	if callback == nil {
		t.Fatal("分片头处理后必须仍有响应超时")
	}
	callback()
	client.Detach()
	if recorder.count(PhaseFailed) != 1 || recorder.count(PhaseTimedOut) != 1 {
		t.Fatalf("timeout/Detach 并发只能有一个失败终态：%+v", recorder.events)
	}
	terminal, done := recorder.terminal()
	if !done || !errors.Is(terminal.Error, ErrSyncTimedOut) {
		t.Fatalf("缺片超时须保持真实失败：%+v", terminal)
	}
}

func TestBatchStartedDetachEmitsFailure(t *testing.T) {
	client, _, _ := newTestClient(t, "")
	recorder := &lifecycleRecorder{}
	client.Observer = recorder
	if err := client.Pull(context.Background(), "42"); err != nil {
		t.Fatal(err)
	}
	head, _ := json.Marshal(map[string]any{
		"workspace_id": "42", "batch_id": "detached", "channel": "wss-chunked", "total_chunks": 2,
	})
	if err := client.HandleMessage(context.Background(), "sync.batch", head); err != nil {
		t.Fatal(err)
	}
	client.Detach()
	if recorder.count(PhaseDetached) != 1 || recorder.count(PhaseFailed) != 1 {
		t.Fatalf("批次开始后的断连必须恰好失败并收尾：%+v", recorder.events)
	}
}

func TestLifecycleThreePagesCompleteAtLastApplied(t *testing.T) {
	client, sender, _ := newTestClient(t, "")
	recorder := &lifecycleRecorder{}
	client.Observer = recorder
	if err := client.Pull(context.Background(), "42"); err != nil {
		t.Fatal(err)
	}
	for page := int64(1); page <= 3; page++ {
		if err := client.HandleMessage(context.Background(), "sync.batch",
			singleFrameEnvelope(t, packageJSON(t, page, nil), page < 3)); err != nil {
			t.Fatal(err)
		}
		_, done := recorder.terminal()
		if page < 3 && done {
			t.Fatalf("第 %d 页不应结束整体同步", page)
		}
		if page == 3 && (!done || recorder.count(PhaseCompleted) != 1) {
			t.Fatal("第三页最终 applied 成功后应恰好完成一次")
		}
	}
	if sender.countOf("sync.pull") != 3 || sender.countOf("sync.applied") != 3 {
		t.Fatalf("三页应分别 pull/applied：%v", sender.types())
	}
}

func TestTimedOutOperationRejectsDirectBatchAndKeepsTimedOutState(t *testing.T) {
	client, _, _ := newTestClient(t, "")
	recorder := &lifecycleRecorder{}
	client.Observer = recorder
	var callback func()
	client.afterFunc = func(_ time.Duration, fn func()) timer {
		callback = fn
		return newControllableTimer()
	}
	if err := client.Pull(context.Background(), "42"); err != nil {
		t.Fatal(err)
	}
	opID := client.taskFor("42").id
	callback()
	// 模拟 ensureInboundTask 与 handleBatch 加锁之间的竞态：直接以同 opID 进入 handleBatch。
	err := client.handleBatch(context.Background(), singleFrameEnvelope(t, packageJSON(t, 1, nil), false), opID)
	if err == nil {
		t.Fatal("已超时操作不得再处理迟到批次")
	}
	if recorder.count(PhaseCompleted) != 0 {
		t.Fatalf("已超时操作绝不能转成完成：%+v", recorder.events)
	}
	client.mu.Lock()
	task := client.tasks["42"]
	client.mu.Unlock()
	if task == nil || !task.timedOut {
		t.Fatalf("已超时标记不得被迟到批次重置：%+v", task)
	}
}

func TestChunkChecksumFailureCleansChannelAndSetsErrorKind(t *testing.T) {
	client, _, _ := newTestClient(t, "")
	recorder := &lifecycleRecorder{}
	client.Observer = recorder
	if err := client.Pull(context.Background(), "42"); err != nil {
		t.Fatal(err)
	}
	payload := packageJSON(t, 1, []WireFileEntry{{
		ChangeID: "c1", ChangeSetID: 1, RelativePath: "big.txt", ChangeType: "create",
		BeforeExisted: false, AfterExisted: true, AfterContent: journal.StringPtr(strings.Repeat("x", 500000)),
	}})
	frames := splitForTest(t, "42", "bad-chunk-hash", payload)
	head, _ := json.Marshal(map[string]any{
		"workspace_id": "42", "batch_id": "bad-chunk-hash", "channel": "wss-chunked",
		"payload_bytes": len(payload), "package_hash": strings.Repeat("0", 64), "total_chunks": len(frames),
	})
	if err := client.HandleMessage(context.Background(), "sync.batch", head); err != nil {
		t.Fatal(err)
	}
	var chunkErr error
	for _, frame := range frames {
		rawFrame, _ := json.Marshal(frame)
		if err := client.HandleMessage(context.Background(), "sync.batch.chunk", rawFrame); err != nil {
			chunkErr = err
			break
		}
	}
	if chunkErr == nil {
		t.Fatal("分片整包哈希校验失败必须返回错误")
	}
	terminal, done := recorder.terminal()
	var lifecycleErr *LifecycleError
	if !done || !errors.As(terminal.Error, &lifecycleErr) || lifecycleErr.Kind != ErrorChecksum {
		t.Fatalf("分片哈希校验失败必须携带 ErrorChecksum：%+v", terminal)
	}
	// 重新拉取收到新 batch_id 时，旧失败 batch_id 必须从 channels 清理，防止泄漏。
	if err := client.Pull(context.Background(), "42"); err != nil {
		t.Fatalf("校验失败释放槽位后应允许重新 Pull：%v", err)
	}
	if err := client.HandleMessage(context.Background(), "sync.batch",
		singleFrameEnvelope(t, packageJSON(t, 1, nil), false)); err != nil {
		t.Fatalf("新批次应用失败：%v", err)
	}
	client.mu.Lock()
	remainingChannels := len(client.channels)
	client.mu.Unlock()
	if remainingChannels != 0 {
		t.Fatalf("同一 workspace 收到新批次后不应残留旧 batch：%d", remainingChannels)
	}
}
