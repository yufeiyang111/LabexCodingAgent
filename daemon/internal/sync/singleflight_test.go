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
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/applier"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/transport"
)

type controllableTimer struct {
	fired chan struct{}
	fire  chan struct{}
	once  sync.Once
}

func newControllableTimer() *controllableTimer {
	return &controllableTimer{fired: make(chan struct{}), fire: make(chan struct{})}
}

func (t *controllableTimer) Stop() bool { return true }

func (t *controllableTimer) expire() {
	t.once.Do(func() { close(t.fire) })
}

func notifyPayload(workspaceID string) json.RawMessage {
	payload, _ := json.Marshal(map[string]any{"workspace_id": workspaceID, "trigger": "test"})
	return payload
}

func requirePhase(t *testing.T, recorder *lifecycleRecorder, phase LifecyclePhase) {
	t.Helper()
	if recorder.count(phase) == 0 {
		t.Fatalf("缺少生命周期阶段 %s：%+v", phase, recorder.events)
	}
}

func TestSingleFlightAutomaticAndManualShareOwnership(t *testing.T) {
	client, sender, _ := newTestClient(t, "")
	recorder := &lifecycleRecorder{}
	client.Observer = recorder
	if err := client.HandleMessage(context.Background(), "sync.notify", notifyPayload("42")); err != nil {
		t.Fatal(err)
	}
	if err := client.Pull(context.Background(), "42"); !errors.Is(err, ErrSyncBusy) {
		t.Fatalf("自动同步中手动 Pull 应返回 ErrSyncBusy，实际 %v", err)
	}
	if sender.countOf("sync.pull") != 1 {
		t.Fatalf("并发触发不能发出第二个 Pull：%v", sender.types())
	}
	notify := notifyPayload("42")
	if err := client.HandleMessage(context.Background(), "sync.notify", notify); err != nil {
		t.Fatalf("重复通知应合并，不应报错：%v", err)
	}
	if sender.countOf("sync.pull") != 1 {
		t.Fatal("活动任务期间合并通知不应立即发第二个 Pull")
	}
	if err := client.HandleMessage(context.Background(), "sync.batch",
		singleFrameEnvelope(t, packageJSON(t, 1, nil), false)); err != nil {
		t.Fatal(err)
	}
	requirePhase(t, recorder, PhaseNotifyDeferred)
	if sender.countOf("sync.pull") != 2 {
		t.Fatalf("合并通知必须在当前页后补一次对账，实际 %v", sender.types())
	}
	if _, done := recorder.terminal(); done {
		t.Fatal("合并通知后的新页尚未成功，不能显示整体完成")
	}
	if err := client.HandleMessage(context.Background(), "sync.batch",
		singleFrameEnvelope(t, packageJSON(t, 2, nil), false)); err != nil {
		t.Fatal(err)
	}
	terminal, done := recorder.terminal()
	if !done || terminal.Phase != PhaseCompleted || terminal.Page != 2 {
		t.Fatalf("合并后的最终页才完成：%+v", terminal)
	}
}

func TestManualTimeoutFailsAndRetryWaitsForDetach(t *testing.T) {
	client, sender, _ := newTestClient(t, "")
	recorder := &lifecycleRecorder{}
	client.Observer = recorder
	fire := make(chan func(), 1)
	client.afterFunc = func(_ time.Duration, fn func()) timer {
		fire <- fn
		return newControllableTimer()
	}
	if err := client.Pull(context.Background(), "42"); err != nil {
		t.Fatal(err)
	}
	expire := <-fire
	expire()
	if !errors.Is(client.Pull(context.Background(), "42"), ErrSyncBusy) {
		t.Fatal("timeout 后旧连接未 Detach，必须继续 busy")
	}
	terminal, done := recorder.terminal()
	if !done || terminal.Phase != PhaseFailed || !errors.Is(terminal.Error, ErrSyncTimedOut) {
		t.Fatalf("timeout 必须有真实失败终态：%+v", terminal)
	}
	client.Detach()
	client.Attach(sender)
	if err := client.Pull(context.Background(), "42"); err != nil {
		t.Fatalf("Detach 收尾后应允许合法重试：%v", err)
	}
	// 旧任务的迟到失败不得结束新 operation。
	client.failOperation("42", terminal.OperationID, errors.New("late old failure"))
	if err := client.Pull(context.Background(), "42"); !errors.Is(err, ErrSyncBusy) {
		t.Fatalf("新 operation 应仍然活动，实际 %v", err)
	}
}

func TestPullAllBusyDoesNotStartAnyWorkspace(t *testing.T) {
	root := t.TempDir()
	first := filepath.Join(root, "first")
	second := filepath.Join(root, "second")
	if err := os.Mkdir(first, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(second, 0o755); err != nil {
		t.Fatal(err)
	}
	client := NewClient(NewEngine(applier.DefaultLimits(), transport.DefaultTransportLimits()), t.TempDir(), []Binding{
		{ProjectID: 1, LocalPath: first}, {ProjectID: 2, LocalPath: second},
	})
	sender := &fakeSender{}
	client.Attach(sender)
	if err := client.Pull(context.Background(), "2"); err != nil {
		t.Fatal(err)
	}
	if err := client.PullAll(context.Background()); !errors.Is(err, ErrSyncBusy) {
		t.Fatalf("任一 workspace busy 时 PullAll 应返回 busy：%v", err)
	}
	if sender.countOf("sync.pull") != 1 {
		t.Fatalf("PullAll 不能部分启动：%v", sender.types())
	}
}

func TestLifecycleIncompleteChunksAndDetachFailAndAllowRetry(t *testing.T) {
	client, sender, _ := newTestClient(t, "")
	recorder := &lifecycleRecorder{}
	client.Observer = recorder
	if err := client.Pull(context.Background(), "42"); err != nil {
		t.Fatal(err)
	}
	head, _ := json.Marshal(map[string]any{
		"workspace_id": "42", "batch_id": "partial", "channel": "wss-chunked", "total_chunks": 2,
	})
	if err := client.HandleMessage(context.Background(), "sync.batch", head); err != nil {
		t.Fatal(err)
	}
	if _, done := recorder.terminal(); done {
		t.Fatal("分片未收齐时不能显示完成")
	}
	client.Detach()
	terminal, done := recorder.terminal()
	if !done || terminal.Phase != PhaseFailed || recorder.count(PhaseDetached) == 0 {
		t.Fatalf("缺片后 Detach 必须产生失败：%+v", terminal)
	}
	client.Attach(sender)
	if err := client.Pull(context.Background(), "42"); err != nil {
		t.Fatalf("Detach 后应允许重试：%v", err)
	}
	client.Detach()
}

func TestLifecycleApplyAndJournalFailuresAllowRetry(t *testing.T) {
	for _, kind := range []string{"apply", "journal"} {
		t.Run(kind, func(t *testing.T) {
			client, _, root := newTestClient(t, "")
			recorder := &lifecycleRecorder{}
			client.Observer = recorder
			blocked := filepath.Join(root, "blocked")
			if err := os.Mkdir(blocked, 0o755); err != nil {
				t.Fatal(err)
			}
			if kind == "apply" {
				if err := os.WriteFile(filepath.Join(blocked, "file"), []byte("not directory"), 0o600); err != nil {
					t.Fatal(err)
				}
			} else {
				// journal 目录被同名文件占用：原子保存无法创建临时文件。
				if err := os.WriteFile(filepath.Join(client.StateDir, "journal"), []byte("file"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := client.Pull(context.Background(), "42"); err != nil {
				t.Fatal(err)
			}
			raw := packageForWorkspace(t, "42", 42, 1, filepath.Join("blocked", "file", "child"), "new")
			err := client.HandleMessage(context.Background(), "sync.batch", dirlockSingleFrameEnvelope(t, "42", 1, raw))
			if err == nil {
				t.Fatal("实际写盘/journal 错误必须返回失败")
			}
			terminal, done := recorder.terminal()
			if !done || terminal.Phase != PhaseFailed || terminal.Error == nil {
				t.Fatalf("写盘/journal 必须有失败终态：%+v", terminal)
			}
			if err := client.Pull(context.Background(), "42"); err != nil {
				client.mu.Lock()
				task := client.tasks["42"]
				client.mu.Unlock()
				t.Fatalf("失败后必须释放活动槽位允许重试：%v, task=%+v", err, task)
			}
			client.Detach()
		})
	}
}

func TestLifecycleMiddlePageFailureDoesNotComplete(t *testing.T) {
	client, sender, _ := newTestClient(t, "")
	recorder := &lifecycleRecorder{}
	client.Observer = recorder
	if err := client.Pull(context.Background(), "42"); err != nil {
		t.Fatal(err)
	}
	if err := client.HandleMessage(context.Background(), "sync.batch",
		singleFrameEnvelope(t, packageJSON(t, 1, nil), true)); err != nil {
		t.Fatal(err)
	}
	client.Attach(&failMessageSender{fakeSender: sender, messageType: "sync.applied", err: errors.New("page 2 send failed")})
	if err := client.HandleMessage(context.Background(), "sync.batch",
		singleFrameEnvelope(t, packageJSON(t, 2, nil), false)); err == nil {
		t.Fatal("中间任务最终页发送失败必须返回错误")
	}
	if recorder.count(PhaseCompleted) != 0 {
		t.Fatal("多页任务失败不能产生完成终态")
	}
	terminal, done := recorder.terminal()
	if !done || terminal.Phase != PhaseFailed || terminal.Page != 2 {
		t.Fatalf("失败页次不准确：%+v", terminal)
	}
}

func TestDistinctWorkspacesDoNotCrossLifecycleState(t *testing.T) {
	root := t.TempDir()
	one := filepath.Join(root, "one")
	two := filepath.Join(root, "two")
	for _, dir := range []string{one, two} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	client := NewClient(NewEngine(applier.DefaultLimits(), transport.DefaultTransportLimits()), t.TempDir(), []Binding{
		{ProjectID: 1, LocalPath: one}, {ProjectID: 2, LocalPath: two},
	})
	client.Attach(&fakeSender{})
	recorder := &lifecycleRecorder{}
	client.Observer = recorder
	for _, id := range []string{"1", "2"} {
		if err := client.Pull(context.Background(), id); err != nil {
			t.Fatal(err)
		}
	}
	if err := client.Pull(context.Background(), "1"); !errors.Is(err, ErrSyncBusy) {
		t.Fatalf("workspace 1 应 busy：%v", err)
	}
	client.Detach()
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	ids := map[uint64]string{}
	for _, event := range recorder.events {
		if previous, ok := ids[event.OperationID]; ok && previous != event.WorkspaceID {
			t.Fatalf("operation %d 串到不同 workspace：%s/%s", event.OperationID, previous, event.WorkspaceID)
		}
		ids[event.OperationID] = event.WorkspaceID
	}
	if len(ids) != 2 {
		t.Fatalf("两个 workspace 应有独立 operation：%+v", recorder.events)
	}
}

func TestLifecycleSingleFrameChecksumFailureAllowsRetry(t *testing.T) {
	client, _, _ := newTestClient(t, "")
	recorder := &lifecycleRecorder{}
	client.Observer = recorder
	if err := client.Pull(context.Background(), "42"); err != nil {
		t.Fatal(err)
	}
	raw := packageJSON(t, 1, nil)
	envelope, _ := json.Marshal(map[string]any{
		"workspace_id": "42", "batch_id": "bad", "channel": "wss-single-frame",
		"package_hash": strings.Repeat("0", 64), "payload": encodeBase64(raw),
	})
	if err := client.HandleMessage(context.Background(), "sync.batch", envelope); err == nil {
		t.Fatal("校验失败必须返回错误")
	}
	terminal, done := recorder.terminal()
	if !done || terminal.Phase != PhaseFailed {
		t.Fatalf("校验失败必须产生失败终态：%+v", terminal)
	}
	if err := client.Pull(context.Background(), "42"); err != nil {
		t.Fatalf("校验失败释放槽位后应允许重试：%v", err)
	}
	client.Detach()
}

func TestPullAllFailureReleasesRemainingReservedWorkspaces(t *testing.T) {
	root := t.TempDir()
	dirs := make([]string, 3)
	for i := range dirs {
		dirs[i] = filepath.Join(root, string(rune('a'+i)))
		if err := os.Mkdir(dirs[i], 0o755); err != nil {
			t.Fatal(err)
		}
	}
	client := NewClient(NewEngine(applier.DefaultLimits(), transport.DefaultTransportLimits()), t.TempDir(), []Binding{
		{ProjectID: 1, LocalPath: dirs[0]},
		{ProjectID: 2, LocalPath: dirs[1]},
		{ProjectID: 3, LocalPath: dirs[2]},
	})
	sender := &failWorkspaceSender{workspaceID: "1"}
	client.Attach(sender)
	if err := client.PullAll(context.Background()); err == nil {
		t.Fatal("首项失败时 PullAll 必须返回错误")
	}
	// 尚未触发的第 2、3 项不能遗留在 tasks / activeDirs 里永久报 busy。
	client.Attach(&fakeSender{})
	if err := client.Pull(context.Background(), "3"); err != nil {
		t.Fatalf("PullAll 失败后未启动的 workspace 3 槽位应已释放，实际：%v", err)
	}
	client.Detach()
}

func encodeBase64(raw []byte) string {
	return base64.StdEncoding.EncodeToString(raw)
}
