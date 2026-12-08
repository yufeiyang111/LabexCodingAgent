package sync

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/journal"
)

type lifecycleRecorder struct {
	mu     sync.Mutex
	events []LifecycleEvent
}

func (r *lifecycleRecorder) OnSyncEvent(event LifecycleEvent) {
	r.mu.Lock()
	r.events = append(r.events, event)
	r.mu.Unlock()
}

func (r *lifecycleRecorder) terminal() (LifecycleEvent, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := len(r.events) - 1; i >= 0; i-- {
		if r.events[i].Phase == PhaseCompleted || r.events[i].Phase == PhaseFailed {
			return r.events[i], true
		}
	}
	return LifecycleEvent{}, false
}

func (r *lifecycleRecorder) count(phase LifecyclePhase) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	count := 0
	for _, event := range r.events {
		if event.Phase == phase {
			count++
		}
	}
	return count
}

type failMessageSender struct {
	*fakeSender
	messageType string
	err         error
}

func (s *failMessageSender) Send(messageType string, payload any) error {
	if messageType == s.messageType {
		return s.err
	}
	return s.fakeSender.Send(messageType, payload)
}

func TestLifecycleCompletesOnlyAfterFinalApplied(t *testing.T) {
	client, _, _ := newTestClient(t, "")
	recorder := &lifecycleRecorder{}
	client.Observer = recorder

	if err := client.Pull(context.Background(), "42"); err != nil {
		t.Fatal(err)
	}
	if _, done := recorder.terminal(); done {
		t.Fatal("sync.pull 返回不能代表同步完成")
	}
	if err := client.HandleMessage(context.Background(), "sync.batch",
		singleFrameEnvelope(t, packageJSON(t, 1, []WireFileEntry{{
			ChangeID: "file-1", ChangeSetID: 1, RelativePath: "single.txt", ChangeType: "create",
			AfterExisted: true, AfterContent: journal.StringPtr("single\n"),
		}}), false)); err != nil {
		t.Fatal(err)
	}
	terminal, ok := recorder.terminal()
	if !ok || terminal.Phase != PhaseCompleted || terminal.OperationID == 0 {
		t.Fatalf("空页应在 sync.applied 成功后完成：%+v, ok=%v", terminal, ok)
	}
	if terminal.Files != 1 || terminal.Cursor != 1 {
		t.Fatalf("非空单页须保留真实文件数与游标：%+v", terminal)
	}
	if recorder.count(PhaseJournalCommitted) != 1 {
		t.Fatal("observer 必须来自真实 journal 提交路径")
	}
}

func TestLifecycleEmptyPageCompletesAfterApplied(t *testing.T) {
	client, sender, _ := newTestClient(t, "")
	recorder := &lifecycleRecorder{}
	client.Observer = recorder
	if err := client.Pull(context.Background(), "42"); err != nil {
		t.Fatal(err)
	}
	if err := client.HandleMessage(context.Background(), "sync.batch",
		singleFrameEnvelope(t, packageJSON(t, 1, nil), false)); err != nil {
		t.Fatal(err)
	}
	terminal, ok := recorder.terminal()
	if !ok || terminal.Phase != PhaseCompleted || terminal.Files != 0 || terminal.AppliedFiles != 0 || terminal.Cursor != 1 {
		t.Fatalf("空页也应有明确成功终态：%+v, ok=%v", terminal, ok)
	}
	if sender.countOf("sync.applied") != 1 || recorder.count(PhaseJournalCommitted) != 1 {
		t.Fatalf("空页终态必须来自 applied 与真实 journal 提交：%v", sender.types())
	}
}

func TestLifecycleAppliedSendFailureIsTerminalFailure(t *testing.T) {
	client, sender, _ := newTestClient(t, "")
	recorder := &lifecycleRecorder{}
	client.Observer = recorder
	sender.err = nil
	client.Attach(&failMessageSender{fakeSender: sender, messageType: "sync.applied", err: errors.New("write closed")})

	if err := client.Pull(context.Background(), "42"); err != nil {
		t.Fatal(err)
	}
	err := client.HandleMessage(context.Background(), "sync.batch",
		singleFrameEnvelope(t, packageJSON(t, 1, nil), false))
	if err == nil {
		t.Fatal("sync.applied 发送失败必须返回错误")
	}
	terminal, ok := recorder.terminal()
	if !ok || terminal.Phase != PhaseFailed || terminal.Error == nil {
		t.Fatalf("sync.applied 失败必须产生失败终态：%+v, ok=%v", terminal, ok)
	}
	if recorder.count(PhaseCompleted) != 0 {
		t.Fatal("sync.applied 发送失败不能显示完成")
	}
}

func TestLifecycleHasMoreStaysActiveUntilLastPage(t *testing.T) {
	client, _, _ := newTestClient(t, "")
	recorder := &lifecycleRecorder{}
	client.Observer = recorder
	ctx := context.Background()
	if err := client.Pull(ctx, "42"); err != nil {
		t.Fatal(err)
	}
	if err := client.HandleMessage(ctx, "sync.batch", singleFrameEnvelope(t, packageJSON(t, 1, nil), true)); err != nil {
		t.Fatal(err)
	}
	if _, done := recorder.terminal(); done {
		t.Fatal("has_more=true 的中间页不能产生整体终态")
	}
	if err := client.HandleMessage(ctx, "sync.batch", singleFrameEnvelope(t, packageJSON(t, 2, nil), false)); err != nil {
		t.Fatal(err)
	}
	terminal, ok := recorder.terminal()
	if !ok || terminal.Phase != PhaseCompleted || terminal.Page != 2 {
		t.Fatalf("最后一页 applied 后才应完成：%+v, ok=%v", terminal, ok)
	}
}
