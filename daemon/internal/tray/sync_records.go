package tray

import "time"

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
