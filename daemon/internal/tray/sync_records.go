package tray

import (
	"log"
	"time"

	daemonsync "github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync"
)

// syncRunTimings 累计一次同步（可能多页）的四段耗时，终态事件时合并成一行统计。
type syncRunTimings struct {
	startedAt                             time.Time
	pulling, verifying, applying, journal time.Duration
	total                                 time.Duration
}

// RecordSyncTimings 记入一条同步耗时记录并重新读取绑定游标。
func (h *StateHub) RecordSyncTimings(workspaceID string, files int, pulling, verifying, applying, journal, total time.Duration) {
	rec := SyncRecord{
		WorkspaceID: workspaceID,
		Files:       files,
		PullingMS:   pulling.Milliseconds(),
		VerifyingMS: verifying.Milliseconds(),
		ApplyingMS:  applying.Milliseconds(),
		JournalMS:   journal.Milliseconds(),
		TotalMS:     total.Milliseconds(),
		RecordedAt:  time.Now(),
	}
	h.appendRecord(rec, "")
	h.writeStatsRow(StatsRow{
		StartedAt:   rec.RecordedAt,
		WorkspaceID: workspaceID,
		Outcome:     StatsOutcomeOK,
		Files:       files,
		Pulling:     pulling,
		Verifying:   verifying,
		Applying:    applying,
		Journal:     journal,
		Total:       total,
	})
	h.RefreshFromSources()
}

// RecordSyncFailure 记入一条同步失败记录。
func (h *StateHub) RecordSyncFailure(workspaceID string, err error) {
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	rec := SyncRecord{
		WorkspaceID: workspaceID,
		Error:       msg,
		RecordedAt:  time.Now(),
	}
	h.appendRecord(rec, msg)
	h.writeStatsRow(StatsRow{
		StartedAt:   rec.RecordedAt,
		WorkspaceID: workspaceID,
		Outcome:     StatsOutcomeFailed,
		ErrorKind:   lifecycleErrorKind(err),
	})
}

func (h *StateHub) appendRecord(rec SyncRecord, msg string) {
	h.mu.Lock()
	records := append([]SyncRecord{rec}, h.snapshot.RecentSyncs...)
	if len(records) > DefaultMaxRecentSyncRecords {
		records = records[:DefaultMaxRecentSyncRecords]
	}
	h.snapshot.RecentSyncs = records
	if msg != "" {
		h.snapshot.LastSyncMessage = msg
	} else if rec.WorkspaceID != "" {
		h.snapshot.LastSyncMessage = "最近同步：project " + rec.WorkspaceID
	}
	snap := cloneSnapshot(h.snapshot)
	subs := h.copySubscribersLocked()
	h.mu.Unlock()

	notifySubscribers(subs, snap)
}

// AttachStats 绑定统计落库出口；nil 表示不落库。
func (h *StateHub) AttachStats(store *StatsStore) {
	h.mu.Lock()
	h.stats = store
	h.mu.Unlock()
}

// AccumulateSyncTimings 累加一页的四段耗时，供终态事件合并成一次同步的摘要行。
//
// sync.Client 的 OnTimings 每页回调一次，而统计口径是「每次同步一行」，
// 所以这里只累加，不写内存观测记录，也不落库。
func (h *StateHub) AccumulateSyncTimings(workspaceID string, pulling, verifying, applying, journal, total time.Duration) {
	if workspaceID == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	acc := h.runTimings[workspaceID]
	if acc == nil {
		acc = &syncRunTimings{startedAt: time.Now()}
		h.runTimings[workspaceID] = acc
	}
	acc.pulling += pulling
	acc.verifying += verifying
	acc.applying += applying
	acc.journal += journal
	acc.total += total
}

// takeStatsRowLocked 在终态事件上取走一次同步的统计行；非终态事件只清理 Detach 残留。
func (h *StateHub) takeStatsRowLocked(event daemonsync.LifecycleEvent, now time.Time) (StatsRow, bool) {
	switch event.Phase {
	case daemonsync.PhaseCompleted, daemonsync.PhaseFailed, daemonsync.PhaseTimedOut:
	case daemonsync.PhaseDetached:
		delete(h.runTimings, event.WorkspaceID)
		return StatsRow{}, false
	default:
		return StatsRow{}, false
	}

	acc := h.runTimings[event.WorkspaceID]
	delete(h.runTimings, event.WorkspaceID)

	row := StatsRow{
		StartedAt:   now,
		WorkspaceID: event.WorkspaceID,
		Outcome:     StatsOutcomeFailed,
		Files:       event.AppliedFiles,
	}
	if acc != nil {
		row.StartedAt = acc.startedAt
		row.Pulling = acc.pulling
		row.Verifying = acc.verifying
		row.Applying = acc.applying
		row.Journal = acc.journal
		row.Total = acc.total
	}
	if activity, ok := h.activities[event.WorkspaceID]; ok &&
		activity.OperationID == event.OperationID && !activity.StartedAt.IsZero() {
		row.StartedAt = activity.StartedAt
	}
	if event.Phase == daemonsync.PhaseCompleted {
		row.Outcome = StatsOutcomeOK
	} else {
		row.ErrorKind = lifecycleErrorKind(event.Error)
	}
	return row, true
}

// writeStatsRow 落一条统计行；失败只记日志，绝不阻断同步。
func (h *StateHub) writeStatsRow(row StatsRow) {
	h.mu.RLock()
	store := h.stats
	h.mu.RUnlock()
	if store == nil {
		return
	}
	if err := store.Record(row); err != nil {
		log.Printf("[stats] 写入同步统计失败：%v", err)
	}
}
