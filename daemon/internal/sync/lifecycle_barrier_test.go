package sync

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/applier"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/transport"
)

type phaseBarrier struct {
	entered chan LifecycleEvent
	release chan struct{}
	events  *lifecycleRecorder
}

func newPhaseBarrier() *phaseBarrier {
	return &phaseBarrier{entered: make(chan LifecycleEvent, 4), release: make(chan struct{}), events: &lifecycleRecorder{}}
}

func (b *phaseBarrier) OnSyncEvent(event LifecycleEvent) {
	b.events.OnSyncEvent(event)
	if event.Phase == PhaseApplying {
		b.entered <- event
		<-b.release
	}
}

func receivePhase(t *testing.T, entered <-chan LifecycleEvent) LifecycleEvent {
	t.Helper()
	select {
	case event := <-entered:
		return event
	case <-time.After(5 * time.Second):
		t.Fatal("真实处理路径未到达测试屏障")
		return LifecycleEvent{}
	}
}

func TestDetachDoesNotReleaseBusyUntilInflightApplyReturns(t *testing.T) {
	client, sender, _ := newTestClient(t, "")
	barrier := newPhaseBarrier()
	client.Observer = barrier
	if err := client.Pull(context.Background(), "42"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- client.HandleMessage(context.Background(), "sync.batch",
			singleFrameEnvelope(t, packageJSON(t, 1, nil), false))
	}()
	event := receivePhase(t, barrier.entered)
	client.Detach()
	waitCtx, cancelWait := context.WithCancel(context.Background())
	cancelWait()
	if err := client.WaitIdle(waitCtx, "42"); !errors.Is(err, context.Canceled) {
		t.Fatalf("apply 未退出时 Detach 不能让 WaitIdle 认为所有权已释放：%v", err)
	}
	client.Attach(sender)
	if err := client.Pull(context.Background(), "42"); !errors.Is(err, ErrSyncBusy) {
		t.Fatalf("旧 apply 未退出时新 Pull 必须 busy：%v", err)
	}
	close(barrier.release)
	if err := <-done; err == nil {
		t.Fatalf("已 Detach 的迟到处理不得返回成功")
	}
	if sender.countOf("sync.applied") != 0 {
		t.Fatalf("已 Detach 的旧 apply 不得借重连新 sender 补发 sync.applied，实际发出 %v", sender.types())
	}
	if err := client.WaitIdle(context.Background(), "42"); err != nil {
		t.Fatal(err)
	}
	if err := client.Pull(context.Background(), "42"); err != nil {
		t.Fatalf("在途 apply 与 Detach 收尾后应允许重试：%v", err)
	}
	client.failOperation("42", event.OperationID, errors.New("late old error"))
	terminal, completed := barrier.events.terminal()
	if !completed || terminal.OperationID == event.OperationID && terminal.Phase == PhaseCompleted {
		t.Fatalf("旧 operation 的迟到事件不能覆盖新任务：%+v", terminal)
	}
	client.Detach()
}

func TestPullAllUsesSameDirectoryConflictBeforeStarting(t *testing.T) {
	root := t.TempDir()
	client := NewClient(NewEngine(applier.DefaultLimits(), transport.DefaultTransportLimits()), t.TempDir(), []Binding{
		{ProjectID: 1, LocalPath: root}, {ProjectID: 2, LocalPath: root},
	})
	sender := &fakeSender{}
	client.Attach(sender)
	if err := client.PullAll(context.Background()); !errors.Is(err, ErrSyncBusy) {
		t.Fatalf("同目录绑定应在启动前返回 busy：%v", err)
	}
	if sender.countOf("sync.pull") != 0 {
		t.Fatalf("同目录冲突时不能启动任何 Pull：%v", sender.types())
	}
}

func TestHasMoreKeepsSameDirectoryLockedUntilFinalPage(t *testing.T) {
	shared := t.TempDir()
	client := NewClient(NewEngine(applier.DefaultLimits(), transport.DefaultTransportLimits()), t.TempDir(), []Binding{
		{ProjectID: 1, LocalPath: shared}, {ProjectID: 2, LocalPath: shared},
	})
	sender := &fakeSender{}
	client.Attach(sender)
	if err := client.Pull(context.Background(), "1"); err != nil {
		t.Fatal(err)
	}
	// 第 1 页 has_more=true 完成并发出续页 pull 后，同一目录仍应处于占用状态。
	if err := client.HandleMessage(context.Background(), "sync.batch",
		dirlockSingleFrameEnvelopeWithMore(t, "1", 1, packageForWorkspace(t, "1", 1, 1, "a.txt", "a"), true)); err != nil {
		t.Fatal(err)
	}
	if err := client.Pull(context.Background(), "2"); !errors.Is(err, ErrSyncBusy) {
		t.Fatalf("多页同步未完结前，同目录的另一个 workspace 必须保持 busy，实际：%v", err)
	}
	if err := client.HandleMessage(context.Background(), "sync.batch",
		dirlockSingleFrameEnvelopeWithMore(t, "1", 2, packageForWorkspace(t, "1", 1, 2, "b.txt", "b"), false)); err != nil {
		t.Fatal(err)
	}
	if err := client.Pull(context.Background(), "2"); err != nil {
		t.Fatalf("多页同步全部完成后，同目录应允许另一个 workspace 拉取：%v", err)
	}
	client.Detach()
}

func dirlockSingleFrameEnvelopeWithMore(t *testing.T, wsID string, cursor int64, raw []byte, hasMore bool) json.RawMessage {
	t.Helper()
	env := map[string]any{
		"workspace_id":        wsID,
		"batch_id":            "batch-more-" + wsID + "-" + string(rune('a'+cursor)),
		"channel":             "wss-single-frame",
		"payload_bytes":       len(raw),
		"package_hash":        payloadSHA256(raw),
		"has_more":            hasMore,
		"after_change_set_id": cursor,
		"next_cursor": map[string]any{
			"after_change_set_id": cursor,
		},
		"payload": base64.StdEncoding.EncodeToString(raw),
	}
	encoded, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}
