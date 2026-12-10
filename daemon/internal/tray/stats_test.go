package tray

import (
	"errors"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	daemonsync "github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync"
)

func nearlyEqual(got, want float64) bool {
	return math.Abs(got-want) < 1e-6
}

func newStatsStoreForTest(t *testing.T) *StatsStore {
	t.Helper()
	store, err := OpenStatsStore(filepath.Join(t.TempDir(), StatsDBFileName))
	if err != nil {
		t.Fatalf("OpenStatsStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func okStatsRow(startedAt time.Time, files int, total time.Duration) StatsRow {
	return StatsRow{
		StartedAt:   startedAt,
		WorkspaceID: "42",
		Outcome:     StatsOutcomeOK,
		Files:       files,
		Pulling:     total / 6,
		Verifying:   total / 12,
		Applying:    total / 2,
		Journal:     total / 4,
		Total:       total,
	}
}

func statsRowCount(t *testing.T, store *StatsStore) int {
	t.Helper()
	var count int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM sync_runs`).Scan(&count); err != nil {
		t.Fatalf("count sync_runs: %v", err)
	}
	return count
}

func TestStatsStoreUsesWALJournalMode(t *testing.T) {
	store := newStatsStoreForTest(t)
	var mode string
	if err := store.db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil {
		t.Fatalf("读取 journal_mode：%v", err)
	}
	if !strings.EqualFold(mode, "wal") {
		t.Fatalf("统计库必须是 WAL 模式，实际 %q", mode)
	}
}

func TestStatsStoreRecordsRowAndAggregatesIt(t *testing.T) {
	store := newStatsStoreForTest(t)
	if err := store.Record(okStatsRow(time.UnixMilli(1_700_000_000_000), 3, 60*time.Millisecond)); err != nil {
		t.Fatalf("Record: %v", err)
	}

	summary, err := store.Summary()
	if err != nil {
		t.Fatalf("Summary: %v", err)
	}
	if summary.Total != 1 || summary.Succeeded != 1 || summary.Failed != 0 {
		t.Fatalf("次数聚合不对：%+v", summary)
	}
	if summary.TotalFiles != 3 {
		t.Fatalf("总文件数应为 3，实际 %d", summary.TotalFiles)
	}
	if summary.AvgTotalMS != 60 {
		t.Fatalf("平均耗时应为 60ms，实际 %d", summary.AvgTotalMS)
	}
	if !nearlyEqual(summary.Timing.Pulling, 1.0/6) || !nearlyEqual(summary.Timing.Applying, 0.5) {
		t.Fatalf("耗时分布不对：%+v", summary.Timing)
	}
}

func TestStatsStoreAggregatesOnlySuccessfulRuns(t *testing.T) {
	store := newStatsStoreForTest(t)
	base := time.UnixMilli(1_700_000_000_000)
	rows := []StatsRow{
		okStatsRow(base, 2, 100*time.Millisecond),
		okStatsRow(base.Add(time.Minute), 4, 300*time.Millisecond),
		{
			StartedAt:   base.Add(2 * time.Minute),
			WorkspaceID: "42",
			Outcome:     StatsOutcomeFailed,
			Files:       7,
			Total:       999 * time.Millisecond,
			ErrorKind:   "apply",
		},
	}
	for _, row := range rows {
		if err := store.Record(row); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}

	summary, err := store.Summary()
	if err != nil {
		t.Fatalf("Summary: %v", err)
	}
	if summary.Total != 3 || summary.Succeeded != 2 || summary.Failed != 1 {
		t.Fatalf("次数聚合不对：%+v", summary)
	}
	if summary.TotalFiles != 6 {
		t.Fatalf("失败同步的文件数不得计入总文件数，实际 %d", summary.TotalFiles)
	}
	if summary.AvgTotalMS != 200 {
		t.Fatalf("平均耗时只算成功同步，应为 200ms，实际 %d", summary.AvgTotalMS)
	}
	// 耗时分布只算成功同步：分母是两次成功同步的 total 之和（400ms）。
	if !nearlyEqual(summary.Timing.Applying, 200.0/400.0) {
		t.Fatalf("耗时分布必须只算成功同步：%+v", summary.Timing)
	}
}

func TestStatsStoreTrimsRowsBeyondCap(t *testing.T) {
	store := newStatsStoreForTest(t)
	base := time.UnixMilli(1_700_000_000_000)

	tx, err := store.db.Begin()
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	stmt, err := tx.Prepare(`INSERT INTO sync_runs
		(started_at, workspace_id, outcome, files, pulling_ms, verifying_ms, applying_ms, journal_ms, total_ms)
		VALUES (?, ?, ?, 0, 0, 0, 0, 0, 0)`)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	for i := 0; i < MaxStatsRows; i++ {
		if _, err := stmt.Exec(base.Add(time.Duration(i)*time.Millisecond).UnixMilli(), "42", StatsOutcomeOK); err != nil {
			t.Fatalf("bulk insert: %v", err)
		}
	}
	if err := stmt.Close(); err != nil {
		t.Fatalf("stmt close: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	store.refreshRowCount()
	if got := statsRowCount(t, store); got != MaxStatsRows {
		t.Fatalf("裁剪前应正好 %d 行，实际 %d", MaxStatsRows, got)
	}

	newest := base.Add(time.Duration(MaxStatsRows) * time.Millisecond)
	if err := store.Record(okStatsRow(newest, 1, time.Millisecond)); err != nil {
		t.Fatalf("Record: %v", err)
	}

	if got := statsRowCount(t, store); got != MaxStatsRows {
		t.Fatalf("超限后必须裁剪回 %d 行，实际 %d", MaxStatsRows, got)
	}
	var oldest int64
	if err := store.db.QueryRow(`SELECT MIN(started_at) FROM sync_runs`).Scan(&oldest); err != nil {
		t.Fatalf("min started_at: %v", err)
	}
	if oldest == base.UnixMilli() {
		t.Fatal("最旧的一行必须被裁掉")
	}
	if oldest != base.Add(time.Millisecond).UnixMilli() {
		t.Fatalf("裁剪后最旧行应为第二条，实际 %d", oldest)
	}
}

func TestStatsStoreConcurrentRecordAndSummaryNeverReportsLocked(t *testing.T) {
	store := newStatsStoreForTest(t)
	const writers = 8
	const perWriter = 25

	var wg sync.WaitGroup
	errCh := make(chan error, writers*perWriter*2)
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < perWriter; i++ {
				row := okStatsRow(time.Now(), i, time.Millisecond)
				row.WorkspaceID = "42"
				if err := store.Record(row); err != nil {
					errCh <- err
				}
			}
		}(w)
	}
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < perWriter; i++ {
				if _, err := store.Summary(); err != nil {
					errCh <- err
				}
			}
		}()
	}
	wg.Wait()
	close(errCh)

	for err := range errCh {
		if strings.Contains(strings.ToLower(err.Error()), "locked") {
			t.Fatalf("并发读写报 database is locked：%v", err)
		}
		t.Fatalf("并发读写失败：%v", err)
	}

	summary, err := store.Summary()
	if err != nil {
		t.Fatalf("Summary: %v", err)
	}
	if summary.Total != writers*perWriter {
		t.Fatalf("并发写入后应记录 %d 行，实际 %d", writers*perWriter, summary.Total)
	}
}

func TestStatsStoreDeletesAllAndBeforeCutoff(t *testing.T) {
	store := newStatsStoreForTest(t)
	now := time.Now()
	for _, startedAt := range []time.Time{now.Add(-100 * 24 * time.Hour), now.Add(-40 * 24 * time.Hour), now} {
		if err := store.Record(okStatsRow(startedAt, 1, time.Millisecond)); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}

	deleted, err := store.DeleteBefore(now.Add(-90 * 24 * time.Hour))
	if err != nil {
		t.Fatalf("DeleteBefore(90d): %v", err)
	}
	if deleted != 1 {
		t.Fatalf("90 天前应删除 1 行，实际 %d", deleted)
	}
	deleted, err = store.DeleteBefore(now.Add(-30 * 24 * time.Hour))
	if err != nil {
		t.Fatalf("DeleteBefore(30d): %v", err)
	}
	if deleted != 1 {
		t.Fatalf("30 天前应再删除 1 行，实际 %d", deleted)
	}

	summary, err := store.Summary()
	if err != nil {
		t.Fatalf("Summary: %v", err)
	}
	if summary.Total != 1 {
		t.Fatalf("剩余应只有最近一行，实际 %d", summary.Total)
	}

	deleted, err = store.DeleteAll()
	if err != nil {
		t.Fatalf("DeleteAll: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("DeleteAll 应删除剩余 1 行，实际 %d", deleted)
	}
	if got := statsRowCount(t, store); got != 0 {
		t.Fatalf("DeleteAll 后应为空，实际 %d", got)
	}
}

func TestStateHubWritesOneStatsRowPerTerminalSync(t *testing.T) {
	hub := NewStateHub(AuthoritativeSources{})
	store := newStatsStoreForTest(t)
	hub.AttachStats(store)

	// 两页同步：四段耗时必须累加成一行，而不是两行。
	hub.AccumulateSyncTimings("42", 10*time.Millisecond, 5*time.Millisecond, 30*time.Millisecond, 5*time.Millisecond, 60*time.Millisecond)
	hub.AccumulateSyncTimings("42", 5*time.Millisecond, 5*time.Millisecond, 20*time.Millisecond, 5*time.Millisecond, 40*time.Millisecond)
	hub.OnSyncEvent(daemonsync.LifecycleEvent{OperationID: 1, WorkspaceID: "42", Phase: daemonsync.PhasePullSent})
	hub.OnSyncEvent(daemonsync.LifecycleEvent{OperationID: 1, WorkspaceID: "42", Phase: daemonsync.PhaseCompleted, Files: 6, AppliedFiles: 6, Cursor: 9})
	// 同一 operation 的重复终态不得重复落库。
	hub.OnSyncEvent(daemonsync.LifecycleEvent{OperationID: 1, WorkspaceID: "42", Phase: daemonsync.PhaseCompleted, Files: 6, AppliedFiles: 6})

	hub.OnSyncEvent(daemonsync.LifecycleEvent{OperationID: 2, WorkspaceID: "42", Phase: daemonsync.PhaseFailed,
		Error: &daemonsync.LifecycleError{Kind: daemonsync.ErrorApply, Err: errors.New("apply failed")}})

	summary, err := store.Summary()
	if err != nil {
		t.Fatalf("Summary: %v", err)
	}
	if summary.Total != 2 || summary.Succeeded != 1 || summary.Failed != 1 {
		t.Fatalf("每次同步只应有一行：%+v", summary)
	}
	if summary.TotalFiles != 6 {
		t.Fatalf("成功同步的写盘文件数应为 6，实际 %d", summary.TotalFiles)
	}
	if summary.AvgTotalMS != 100 {
		t.Fatalf("两页耗时必须累加为 100ms，实际 %d", summary.AvgTotalMS)
	}

	var errorKind string
	if err := store.db.QueryRow(`SELECT error_kind FROM sync_runs WHERE outcome = ?`, StatsOutcomeFailed).Scan(&errorKind); err != nil {
		t.Fatalf("读取失败行: %v", err)
	}
	if errorKind != string(daemonsync.ErrorApply) {
		t.Fatalf("失败行必须记 error_kind=apply，实际 %q", errorKind)
	}
}

func TestStateHubRecordSyncTimingsAndFailureWriteStatsRows(t *testing.T) {
	hub := NewStateHub(AuthoritativeSources{})
	store := newStatsStoreForTest(t)
	hub.AttachStats(store)

	hub.RecordSyncTimings("42", 3, 10*time.Millisecond, 5*time.Millisecond, 30*time.Millisecond, 5*time.Millisecond, 60*time.Millisecond)
	hub.RecordSyncFailure("42", &daemonsync.LifecycleError{Kind: daemonsync.ErrorTransport, Err: errors.New("broken pipe")})

	summary, err := store.Summary()
	if err != nil {
		t.Fatalf("Summary: %v", err)
	}
	if summary.Total != 2 || summary.Succeeded != 1 || summary.Failed != 1 {
		t.Fatalf("显式记录入口也必须落库：%+v", summary)
	}
	var errorKind string
	if err := store.db.QueryRow(`SELECT error_kind FROM sync_runs WHERE outcome = ?`, StatsOutcomeFailed).Scan(&errorKind); err != nil {
		t.Fatalf("读取失败行: %v", err)
	}
	if errorKind != string(daemonsync.ErrorTransport) {
		t.Fatalf("失败行必须记 error_kind=transport，实际 %q", errorKind)
	}
}

func TestStateHubStatsWriteFailureDoesNotBlockSync(t *testing.T) {
	hub := NewStateHub(AuthoritativeSources{})
	store := newStatsStoreForTest(t)
	hub.AttachStats(store)
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	hub.RecordSyncTimings("42", 1, time.Millisecond, time.Millisecond, time.Millisecond, time.Millisecond, 5*time.Millisecond)
	hub.RecordSyncFailure("42", errors.New("dir locked"))
	hub.OnSyncEvent(daemonsync.LifecycleEvent{OperationID: 1, WorkspaceID: "42", Phase: daemonsync.PhaseCompleted, AppliedFiles: 2})

	if len(hub.Snapshot().RecentSyncs) != 3 {
		t.Fatalf("统计写入失败不得阻断同步观测：%+v", hub.Snapshot().RecentSyncs)
	}
}
