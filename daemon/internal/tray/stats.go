// 唯一职责：把每次同步的摘要行落进 <状态目录>/stats.db（SQLite WAL），并提供聚合查询与按条件清理。
//
// 统计是观测数据，不是同步状态：写入失败只把错误返回给调用方（StateHub 记日志），
// 绝不阻断同步；删除只丢历史统计，不影响 journal 与游标。
package tray

import (
	"database/sql"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// 同步摘要行的 outcome 取值（协议常量，全仓库只定义一次）。
const (
	StatsOutcomeOK     = "ok"
	StatsOutcomeFailed = "failed"
)

var statsSchemaStatements = []string{
	`CREATE TABLE IF NOT EXISTS sync_runs (
  id              INTEGER PRIMARY KEY AUTOINCREMENT,
  started_at      INTEGER NOT NULL,
  workspace_id    TEXT    NOT NULL,
  outcome         TEXT    NOT NULL,
  files           INTEGER NOT NULL DEFAULT 0,
  pulling_ms      INTEGER NOT NULL DEFAULT 0,
  verifying_ms    INTEGER NOT NULL DEFAULT 0,
  applying_ms     INTEGER NOT NULL DEFAULT 0,
  journal_ms      INTEGER NOT NULL DEFAULT 0,
  total_ms        INTEGER NOT NULL DEFAULT 0,
  error_kind      TEXT
)`,
	`CREATE INDEX IF NOT EXISTS idx_sync_runs_started ON sync_runs(started_at)`,
	`CREATE INDEX IF NOT EXISTS idx_sync_runs_workspace ON sync_runs(workspace_id)`,
}

const insertStatsRowSQL = `INSERT INTO sync_runs
	(started_at, workspace_id, outcome, files, pulling_ms, verifying_ms, applying_ms, journal_ms, total_ms, error_kind)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

// trimStatsRowsSQL 保留 started_at 最新的 MaxStatsRows 行；id 作为并列时的确定性次序。
const trimStatsRowsSQL = `DELETE FROM sync_runs WHERE id NOT IN (
	SELECT id FROM sync_runs ORDER BY started_at DESC, id DESC LIMIT ?)`

// summarySQL 的口径见设计 §7.2.3：平均耗时与耗时分布只算 outcome='ok'。
const summarySQL = `SELECT
	COUNT(*),
	COALESCE(SUM(CASE WHEN outcome = 'ok' THEN 1 ELSE 0 END), 0),
	COALESCE(SUM(CASE WHEN outcome = 'failed' THEN 1 ELSE 0 END), 0),
	COALESCE(SUM(CASE WHEN outcome = 'ok' THEN files ELSE 0 END), 0),
	COALESCE(AVG(CASE WHEN outcome = 'ok' THEN total_ms END), 0),
	COALESCE(SUM(CASE WHEN outcome = 'ok' THEN pulling_ms ELSE 0 END), 0),
	COALESCE(SUM(CASE WHEN outcome = 'ok' THEN verifying_ms ELSE 0 END), 0),
	COALESCE(SUM(CASE WHEN outcome = 'ok' THEN applying_ms ELSE 0 END), 0),
	COALESCE(SUM(CASE WHEN outcome = 'ok' THEN journal_ms ELSE 0 END), 0),
	COALESCE(SUM(CASE WHEN outcome = 'ok' THEN total_ms ELSE 0 END), 0)
FROM sync_runs`

// StatsRow 是一次同步的摘要行（设计 §7.2）：只记摘要，不记具体改了哪些文件。
type StatsRow struct {
	StartedAt   time.Time
	WorkspaceID string
	Outcome     string
	Files       int
	Pulling     time.Duration
	Verifying   time.Duration
	Applying    time.Duration
	Journal     time.Duration
	Total       time.Duration
	ErrorKind   string
}

// StatsTimingShare 是四段耗时占总耗时的比例（只统计成功同步）。
type StatsTimingShare struct {
	Pulling   float64 `json:"pulling"`
	Verifying float64 `json:"verifying"`
	Applying  float64 `json:"applying"`
	Journal   float64 `json:"journal"`
}

// StatsSummary 是累计统计的只读投影（设计 §6.2），不含凭据、token 或路径。
type StatsSummary struct {
	Total      int64            `json:"total"`
	Succeeded  int64            `json:"succeeded"`
	Failed     int64            `json:"failed"`
	TotalFiles int64            `json:"totalFiles"`
	AvgTotalMS int64            `json:"avgTotalMs"`
	Timing     StatsTimingShare `json:"timing"`
}

// StatsStore 是统计库的进程内句柄；所有方法可并发调用。
type StatsStore struct {
	mu   sync.Mutex
	db   *sql.DB
	rows int64
}

// OpenStatsStore 打开（或创建）统计库并确保表结构存在。
//
// DSN 里的 _pragma 对每条新连接生效：WAL 让看板查询与同步结束写入互不阻塞，
// busy_timeout 让并发写等待而不是立刻报 database is locked。
func OpenStatsStore(path string) (*StatsStore, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("统计库路径为空")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("创建统计库目录失败：%w", err)
	}
	dsn := fmt.Sprintf("%s?_pragma=busy_timeout(%d)&_pragma=journal_mode(WAL)",
		path, DefaultStatsBusyTimeout.Milliseconds())
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("打开统计库失败：%w", err)
	}
	for _, statement := range statsSchemaStatements {
		if _, err := db.Exec(statement); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("初始化统计表失败：%w", err)
		}
	}
	store := &StatsStore{db: db}
	if err := store.refreshRowCount(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return store, nil
}

// Close 关闭统计库；重复调用安全，关闭后的写入返回错误而不是 panic。
func (s *StatsStore) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	err := s.db.Close()
	s.db = nil
	return err
}

// Record 写入一条同步摘要行，并在超过上限时裁剪最旧的行。
func (s *StatsStore) Record(row StatsRow) error {
	if s == nil {
		return errors.New("统计库未打开")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return errors.New("统计库未打开")
	}
	var errorKind any
	if row.ErrorKind != "" {
		errorKind = row.ErrorKind
	}
	if _, err := s.db.Exec(insertStatsRowSQL,
		row.StartedAt.UnixMilli(), row.WorkspaceID, row.Outcome, row.Files,
		row.Pulling.Milliseconds(), row.Verifying.Milliseconds(), row.Applying.Milliseconds(),
		row.Journal.Milliseconds(), row.Total.Milliseconds(), errorKind); err != nil {
		return fmt.Errorf("写入同步统计失败：%w", err)
	}
	s.rows++
	if s.rows > MaxStatsRows {
		return s.trimLocked()
	}
	return nil
}

// Summary 返回累计统计与耗时分布。
func (s *StatsStore) Summary() (StatsSummary, error) {
	if s == nil {
		return StatsSummary{}, errors.New("统计库未打开")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return StatsSummary{}, errors.New("统计库未打开")
	}
	var (
		total, succeeded, failed, totalFiles           int64
		avgTotal                                       float64
		pulling, verifying, applying, journal, totalMS int64
	)
	if err := s.db.QueryRow(summarySQL).Scan(&total, &succeeded, &failed, &totalFiles, &avgTotal,
		&pulling, &verifying, &applying, &journal, &totalMS); err != nil {
		return StatsSummary{}, fmt.Errorf("聚合统计失败：%w", err)
	}
	out := StatsSummary{
		Total:      total,
		Succeeded:  succeeded,
		Failed:     failed,
		TotalFiles: totalFiles,
		AvgTotalMS: int64(math.Round(avgTotal)),
	}
	if totalMS > 0 {
		out.Timing = StatsTimingShare{
			Pulling:   float64(pulling) / float64(totalMS),
			Verifying: float64(verifying) / float64(totalMS),
			Applying:  float64(applying) / float64(totalMS),
			Journal:   float64(journal) / float64(totalMS),
		}
	}
	return out, nil
}

// DeleteBefore 删除 started_at 早于 cutoff 的统计行，返回删除行数。
func (s *StatsStore) DeleteBefore(cutoff time.Time) (int64, error) {
	if s == nil {
		return 0, errors.New("统计库未打开")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return 0, errors.New("统计库未打开")
	}
	result, err := s.db.Exec(`DELETE FROM sync_runs WHERE started_at < ?`, cutoff.UnixMilli())
	if err != nil {
		return 0, fmt.Errorf("按时间清理统计失败：%w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("读取清理行数失败：%w", err)
	}
	if err := s.refreshRowCountLocked(); err != nil {
		return affected, err
	}
	return affected, nil
}

// DeleteAll 清空统计历史，返回删除行数。
func (s *StatsStore) DeleteAll() (int64, error) {
	if s == nil {
		return 0, errors.New("统计库未打开")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return 0, errors.New("统计库未打开")
	}
	result, err := s.db.Exec(`DELETE FROM sync_runs`)
	if err != nil {
		return 0, fmt.Errorf("清空统计失败：%w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("读取清理行数失败：%w", err)
	}
	if err := s.refreshRowCountLocked(); err != nil {
		return affected, err
	}
	return affected, nil
}

// refreshRowCount 重新读取行数；删除类操作与裁剪之后调用。
func (s *StatsStore) refreshRowCount() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refreshRowCountLocked()
}

func (s *StatsStore) refreshRowCountLocked() error {
	if s.db == nil {
		return errors.New("统计库未打开")
	}
	var count int64
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM sync_runs`).Scan(&count); err != nil {
		return fmt.Errorf("读取统计行数失败：%w", err)
	}
	s.rows = count
	return nil
}

// trimLocked 把行数裁回上限；删除留下的空闲页由后续 INSERT 复用，不做 VACUUM。
func (s *StatsStore) trimLocked() error {
	if _, err := s.db.Exec(trimStatsRowsSQL, MaxStatsRows); err != nil {
		return fmt.Errorf("裁剪统计历史失败：%w", err)
	}
	return s.refreshRowCountLocked()
}
