package tray

import (
	"errors"
	"sort"
	"time"

	daemonsync "github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync"
)

// SyncActivity 是 Client observer 的当前活动投影，不是独立进度事实源。
type SyncActivity struct {
	OperationID  uint64    `json:"operationId"`
	WorkspaceID  string    `json:"workspaceId"`
	Phase        string    `json:"phase"`
	Source       string    `json:"source,omitempty"`
	Page         int       `json:"page"`
	HasMore      bool      `json:"hasMore"`
	Files        int       `json:"files"`
	AppliedFiles int       `json:"appliedFiles"`
	Cursor       int64     `json:"cursor"`
	Error        string    `json:"error,omitempty"`
	ErrorKind    string    `json:"errorKind,omitempty"`
	StartedAt    time.Time `json:"startedAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

// OnSyncEvent 实现 sync.LifecycleObserver；StateHub 只消费结构化事实。
func (h *StateHub) OnSyncEvent(event daemonsync.LifecycleEvent) {
	if event.WorkspaceID == "" || event.OperationID == 0 {
		return
	}
	now := time.Now()
	h.mu.Lock()
	if event.OperationID < h.latestOperation[event.WorkspaceID] {
		h.mu.Unlock()
		return
	}
	if h.terminalOperation[event.WorkspaceID] == event.OperationID && event.Phase != daemonsync.PhaseDetached {
		// 已进入终态的操作不再接受同 ID 迟到的非终态事件或重复终态；
		// 仅保留 PhaseDetached 以清除超时/断连后等待旧处理收尾的活动槽位。
		h.mu.Unlock()
		return
	}
	// 统计行必须在活动槽位被清掉之前取走（started_at 来自活动槽位）。
	statsRow, hasStatsRow := h.takeStatsRowLocked(event, now)
	switch event.Phase {
	case daemonsync.PhaseCompleted:
		delete(h.activities, event.WorkspaceID)
		h.terminalOperation[event.WorkspaceID] = event.OperationID
		h.appendRecordLocked(SyncRecord{WorkspaceID: event.WorkspaceID, OperationID: event.OperationID,
			State: string(event.Phase), Page: event.Page, Files: event.Files,
			AppliedFiles: event.AppliedFiles, Cursor: event.Cursor, RecordedAt: now})
	case daemonsync.PhaseFailed, daemonsync.PhaseTimedOut:
		errKind := lifecycleErrorKind(event.Error)
		if event.Phase == daemonsync.PhaseTimedOut || errKind == string(daemonsync.ErrorDetach) {
			// timeout 或断连尚有在途处理时保留活动槽位，直到收到 PhaseDetached。
			h.updateActivityLocked(event, now)
		} else {
			delete(h.activities, event.WorkspaceID)
		}
		h.terminalOperation[event.WorkspaceID] = event.OperationID
		h.appendRecordLocked(SyncRecord{WorkspaceID: event.WorkspaceID, OperationID: event.OperationID,
			State: string(event.Phase), Page: event.Page, Files: event.Files, AppliedFiles: event.AppliedFiles,
			Cursor: event.Cursor, Error: errorText(event.Error), ErrorKind: errKind, RecordedAt: now})
	case daemonsync.PhaseDetached:
		h.terminalOperation[event.WorkspaceID] = event.OperationID
		delete(h.activities, event.WorkspaceID)
	default:
		h.updateActivityLocked(event, now)
	}
	h.latestOperation[event.WorkspaceID] = event.OperationID
	h.snapshot.ActiveSyncs = make([]SyncActivity, 0, len(h.activities))
	for _, activity := range h.activities {
		h.snapshot.ActiveSyncs = append(h.snapshot.ActiveSyncs, activity)
	}
	sort.Slice(h.snapshot.ActiveSyncs, func(i, j int) bool {
		return h.snapshot.ActiveSyncs[i].WorkspaceID < h.snapshot.ActiveSyncs[j].WorkspaceID
	})
	h.snapshot.Syncing = len(h.activities) != 0
	h.snapshot.LastSyncMessage = lifecycleMessage(event)
	snap := cloneSnapshot(h.snapshot)
	subs := h.copySubscribersLocked()
	h.mu.Unlock()
	notifySubscribers(subs, snap)
	if hasStatsRow {
		h.writeStatsRow(statsRow)
	}
	if event.Phase == daemonsync.PhaseCompleted || event.Phase == daemonsync.PhaseFailed ||
		event.Phase == daemonsync.PhaseTimedOut {
		h.RefreshFromSources()
	}
}

func (h *StateHub) updateActivityLocked(event daemonsync.LifecycleEvent, now time.Time) {
	activity := h.activities[event.WorkspaceID]
	activity.OperationID = event.OperationID
	activity.WorkspaceID = event.WorkspaceID
	activity.Phase = string(event.Phase)
	activity.Source = event.Source
	activity.Page = event.Page
	activity.HasMore = event.HasMore
	activity.Files = event.Files
	activity.AppliedFiles = event.AppliedFiles
	activity.Cursor = event.Cursor
	activity.Error = errorText(event.Error)
	activity.ErrorKind = lifecycleErrorKind(event.Error)
	if activity.StartedAt.IsZero() {
		activity.StartedAt = now
	}
	activity.UpdatedAt = now
	h.activities[event.WorkspaceID] = activity
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func lifecycleErrorKind(err error) string {
	var lifecycleErr *daemonsync.LifecycleError
	if errors.As(err, &lifecycleErr) {
		return string(lifecycleErr.Kind)
	}
	return ""
}

func lifecycleMessage(event daemonsync.LifecycleEvent) string {
	if event.Error != nil {
		return "project " + event.WorkspaceID + "：" + event.Error.Error()
	}
	return "project " + event.WorkspaceID + "：" + string(event.Phase)
}

func (h *StateHub) appendRecordLocked(record SyncRecord) {
	records := append([]SyncRecord{record}, h.snapshot.RecentSyncs...)
	if len(records) > DefaultMaxRecentSyncRecords {
		records = records[:DefaultMaxRecentSyncRecords]
	}
	h.snapshot.RecentSyncs = records
}
