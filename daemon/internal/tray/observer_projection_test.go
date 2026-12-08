package tray

import (
	"errors"
	"testing"

	daemonsync "github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync"
)

func TestStateHubProjectsOnlyAuthoritativeTerminalLifecycle(t *testing.T) {
	hub := NewStateHub(AuthoritativeSources{})
	hub.OnSyncEvent(daemonsync.LifecycleEvent{OperationID: 1, WorkspaceID: "42", Phase: daemonsync.PhasePullSent, Page: 1})
	hub.OnSyncEvent(daemonsync.LifecycleEvent{OperationID: 1, WorkspaceID: "42", Phase: daemonsync.PhaseBatchComplete, Page: 1})
	hub.OnSyncEvent(daemonsync.LifecycleEvent{OperationID: 1, WorkspaceID: "42", Phase: daemonsync.PhasePageApplied, Page: 1, Files: 2})
	snap := hub.Snapshot()
	if !snap.Syncing || len(snap.ActiveSyncs) != 1 || snap.ActiveSyncs[0].Phase != string(daemonsync.PhasePageApplied) {
		t.Fatalf("batch.complete/page apply 都不能提前完成：%+v", snap)
	}
	if len(snap.RecentSyncs) != 0 {
		t.Fatal("中间页不能写成最近完成记录")
	}
	hub.OnSyncEvent(daemonsync.LifecycleEvent{OperationID: 1, WorkspaceID: "42", Phase: daemonsync.PhaseCompleted, Page: 1, Files: 2, Cursor: 8})
	snap = hub.Snapshot()
	if snap.Syncing || len(snap.ActiveSyncs) != 0 || len(snap.RecentSyncs) != 1 {
		t.Fatalf("最终 applied 成功后才记录完成：%+v", snap)
	}
	if snap.RecentSyncs[0].State != string(daemonsync.PhaseCompleted) || snap.RecentSyncs[0].Cursor != 8 {
		t.Fatalf("最近记录缺少真实终态或游标：%+v", snap.RecentSyncs[0])
	}
}

func TestStateHubLocalFailureReleasesActivity(t *testing.T) {
	hub := NewStateHub(AuthoritativeSources{})
	hub.OnSyncEvent(daemonsync.LifecycleEvent{OperationID: 1, WorkspaceID: "42", Phase: daemonsync.PhaseApplying, Page: 1})
	hub.OnSyncEvent(daemonsync.LifecycleEvent{OperationID: 1, WorkspaceID: "42", Phase: daemonsync.PhaseFailed,
		Error: &daemonsync.LifecycleError{Kind: daemonsync.ErrorApply, Err: errors.New("apply failed")}})
	snapshot := hub.Snapshot()
	if snapshot.Syncing || len(snapshot.ActiveSyncs) != 0 {
		t.Fatalf("本地失败已经释放槽位，StateHub 不得继续显示同步中：%+v", snapshot.ActiveSyncs)
	}
	if len(snapshot.RecentSyncs) != 1 || snapshot.RecentSyncs[0].State != string(daemonsync.PhaseFailed) ||
		snapshot.RecentSyncs[0].ErrorKind != string(daemonsync.ErrorApply) {
		t.Fatalf("本地失败必须留下结构化失败记录：%+v", snapshot.RecentSyncs)
	}
}

func TestStateHubTimeoutStaysBusyAndLateEventCannotOverwrite(t *testing.T) {
	hub := NewStateHub(AuthoritativeSources{})
	hub.OnSyncEvent(daemonsync.LifecycleEvent{OperationID: 1, WorkspaceID: "42", Phase: daemonsync.PhasePullSent, Page: 1})
	hub.OnSyncEvent(daemonsync.LifecycleEvent{OperationID: 1, WorkspaceID: "42", Phase: daemonsync.PhaseTimedOut, Error: daemonsync.ErrSyncTimedOut})
	hub.OnSyncEvent(daemonsync.LifecycleEvent{OperationID: 1, WorkspaceID: "42", Phase: daemonsync.PhaseFailed, Error: daemonsync.ErrSyncTimedOut})
	snap := hub.Snapshot()
	if !snap.Syncing || len(snap.ActiveSyncs) != 1 {
		t.Fatalf("timeout 后旧连接未收尾必须保持活动：%+v", snap)
	}
	if len(snap.RecentSyncs) != 1 || snap.RecentSyncs[0].Error == "" {
		t.Fatalf("timeout 必须有失败最近记录：%+v", snap.RecentSyncs)
	}
	hub.OnSyncEvent(daemonsync.LifecycleEvent{OperationID: 1, WorkspaceID: "42", Phase: daemonsync.PhaseDetached, Error: errors.New("closed")})
	if hub.Snapshot().Syncing {
		t.Fatal("Detach 释放活动后才可允许重试")
	}
	hub.OnSyncEvent(daemonsync.LifecycleEvent{OperationID: 2, WorkspaceID: "42", Phase: daemonsync.PhasePullSent, Page: 1})
	hub.OnSyncEvent(daemonsync.LifecycleEvent{OperationID: 1, WorkspaceID: "42", Phase: daemonsync.PhaseFailed, Error: errors.New("late")})
	snap = hub.Snapshot()
	if len(snap.ActiveSyncs) != 1 || snap.ActiveSyncs[0].OperationID != 2 || snap.ActiveSyncs[0].Error != "" {
		t.Fatalf("旧任务迟到事件不能覆盖新活动：%+v", snap.ActiveSyncs)
	}
}

func TestStateHubDetachWithInflightApplyStaysBusyUntilDetached(t *testing.T) {
	hub := NewStateHub(AuthoritativeSources{})
	hub.OnSyncEvent(daemonsync.LifecycleEvent{OperationID: 1, WorkspaceID: "42", Phase: daemonsync.PhaseApplying, Page: 1})
	hub.OnSyncEvent(daemonsync.LifecycleEvent{OperationID: 1, WorkspaceID: "42", Phase: daemonsync.PhaseFailed,
		Error: &daemonsync.LifecycleError{Kind: daemonsync.ErrorDetach, Err: errors.New("disconnected")}})
	snap := hub.Snapshot()
	if !snap.Syncing || len(snap.ActiveSyncs) != 1 {
		t.Fatalf("断连时在途 apply 尚未结束，StateHub 不得提前置为空闲：%+v", snap)
	}
	if len(snap.RecentSyncs) != 1 || snap.RecentSyncs[0].ErrorKind != string(daemonsync.ErrorDetach) {
		t.Fatalf("断连失败必须记录 ErrorDetach：%+v", snap.RecentSyncs)
	}
	hub.OnSyncEvent(daemonsync.LifecycleEvent{OperationID: 1, WorkspaceID: "42", Phase: daemonsync.PhaseDetached,
		Error: &daemonsync.LifecycleError{Kind: daemonsync.ErrorDetach, Err: errors.New("disconnected")}})
	snap = hub.Snapshot()
	if snap.Syncing || len(snap.ActiveSyncs) != 0 {
		t.Fatalf("收到 PhaseDetached 后活动状态必须清空：%+v", snap)
	}
}

func TestStateHubIgnoresLateNonTerminalEventsForTerminalOperation(t *testing.T) {
	hub := NewStateHub(AuthoritativeSources{})
	hub.OnSyncEvent(daemonsync.LifecycleEvent{OperationID: 1, WorkspaceID: "42", Phase: daemonsync.PhasePullSent, Page: 1})
	hub.OnSyncEvent(daemonsync.LifecycleEvent{OperationID: 1, WorkspaceID: "42", Phase: daemonsync.PhaseCompleted, Page: 1, Cursor: 5})
	hub.OnSyncEvent(daemonsync.LifecycleEvent{OperationID: 1, WorkspaceID: "42", Phase: daemonsync.PhaseApplying, Page: 1})
	snap := hub.Snapshot()
	if snap.Syncing || len(snap.ActiveSyncs) != 0 {
		t.Fatalf("已终结任务的同 ID 迟到非终态事件不能复活活动槽位：%+v", snap)
	}
}
