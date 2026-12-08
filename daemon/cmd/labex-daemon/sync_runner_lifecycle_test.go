package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	stdsync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/applier"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/transport"
)

func TestSyncRunnerDetachWaitsForInflightClientWork(t *testing.T) {
	root := t.TempDir()
	client := sync.NewClient(sync.NewEngine(applier.DefaultLimits(), transport.DefaultTransportLimits()), t.TempDir(),
		[]sync.Binding{{ProjectID: 42, LocalPath: root}})
	sender := &fakeSyncSender{}
	client.Attach(sender)
	barrier := &syncApplyBarrier{
		entered:    make(chan struct{}),
		release:    make(chan struct{}),
		detachSeen: make(chan struct{}),
	}
	client.Observer = barrier
	if err := client.Pull(context.Background(), "42"); err != nil {
		t.Fatal(err)
	}
	runner := &syncRunner{client: client}
	done := make(chan error, 1)
	go func() { done <- runner.Handle("sync.batch", singleFrameBatchForMainTest()) }()
	<-barrier.entered
	detached := make(chan struct{})
	go func() {
		runner.Detach()
		close(detached)
	}()
	// 确保 runner.Detach 已经进入 client.Detach() 并卡在 WaitIdle 上，再测试重连 Attach 竞态。
	select {
	case <-barrier.detachSeen:
	case <-time.After(3 * time.Second):
		t.Fatal("runner.Detach 未触发 client.Detach")
	}
	client.Attach(sender)
	if err := client.Pull(context.Background(), "42"); !errors.Is(err, sync.ErrSyncBusy) {
		t.Fatalf("runner Detach 在旧 apply 收尾前不能允许新 Pull：%v", err)
	}
	select {
	case <-detached:
		t.Fatal("旧 apply 未返回时 Detach 不应完成")
	default:
	}
	close(barrier.release)
	if err := <-done; err == nil {
		t.Fatal("Detach 后最终 applied 不得伪装成成功")
	}
	if got := sender.appliedCount.Load(); got != 0 {
		t.Fatalf("已 Detach 的旧 apply 不得借新 Attach 的 sender 补发 sync.applied，实际 %d", got)
	}
	<-detached
	client.Attach(sender)
	if err := client.Pull(context.Background(), "42"); err != nil {
		t.Fatalf("Detach 与旧 apply 完成后应允许重试：%v", err)
	}
	client.Detach()
}

type syncApplyBarrier struct {
	entered    chan struct{}
	release    chan struct{}
	detachSeen chan struct{}
	detachOnce stdsync.Once
}

func (b *syncApplyBarrier) OnSyncEvent(event sync.LifecycleEvent) {
	if event.Phase == sync.PhaseApplying {
		close(b.entered)
		<-b.release
	}
	if errors.Is(event.Error, sync.ErrSyncDetached) {
		b.detachOnce.Do(func() { close(b.detachSeen) })
	}
}

type fakeSyncSender struct {
	appliedCount atomic.Int32
}

func (s *fakeSyncSender) Send(messageType string, _ any) error {
	if messageType == "sync.applied" {
		s.appliedCount.Add(1)
	}
	return nil
}

func singleFrameBatchForMainTest() json.RawMessage {
	raw := []byte(`{"workspaceId":"42","projectId":42,"changeSets":[],"changedFiles":[]}`)
	payload, _ := json.Marshal(map[string]any{
		"workspace_id": "42", "batch_id": "runner-barrier", "channel": "wss-single-frame",
		"payload": base64.StdEncoding.EncodeToString(raw),
	})
	return payload
}
