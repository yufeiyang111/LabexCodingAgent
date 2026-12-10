// journalstore.go 把 journal 持久化为 JSONL 文件。
//
// 为什么是 JSONL 而不是单个 JSON 文档：追加写是 O(1)，且崩溃时最多丢最后一行。
// 整体重写的话，写到一半崩溃会让整个 journal 不可读——回退依据全部消失。
//
// 内容字段的压缩在 journalcodec.go，本文件只管文件读写与格式。
package journal

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// JournalStore 把 journal 持久化为 JSONL。
type JournalStore struct {
	// Path 是 journal 文件路径（如 %LOCALAPPDATA%\LabexAgent\journal\{projectId}.jsonl）。
	Path string
	mu   sync.Mutex
}

// NewJournalStore 创建 store。
func NewJournalStore(path string) *JournalStore {
	return &JournalStore{Path: path}
}

// journalHeader 是文件第一行，记录版本与游标。
//
// 单独一行的原因：游标会在不追加条目的情况下推进（例如整批被 skip），
// 把游标塞进条目里会需要一个"空操作条目"。
//
// 尾巴扫描的续拉点也在这里：它和游标一样是"这个目录同步到哪了"的一部分，
// 但推进条件不同（游标只增，续拉点随每次请求前移）。旧版本文件没有这两个
// 字段，解析出来是空串——等价于"还没扫过尾巴"，下一轮会从头扫一遍，
// 结果是重复交付而不是漏交付。
type journalHeader struct {
	Version        int    `json:"version"`
	Cursor         int64  `json:"cursor"`
	TailUpdateTime string `json:"tailUpdateTime,omitempty"`
	TailChangeID   string `json:"tailChangeId,omitempty"`
}

// Load 读取 journal。文件不存在时返回空 journal（首次同步的正常路径）。
func (s *JournalStore) Load() (*Journal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadLocked()
}

func (s *JournalStore) loadLocked() (*Journal, error) {
	raw, err := os.ReadFile(s.Path)
	if err != nil {
		if isJournalAbsentError(s.Path, err) {
			return NewJournal(), nil
		}
		return nil, fmt.Errorf("read journal %s: %w", s.Path, err)
	}
	if len(raw) == 0 {
		return NewJournal(), nil
	}

	journal := NewJournal()
	for _, line := range splitLines(raw) {
		if len(line) == 0 {
			continue
		}
		// 每一行先尝试解析为 header，再尝试解析为 entry。
		// 用两个独立结构而不是一个"可能是什么"的联合体：
		// entry 一定带 path，header 一定没有，判据明确。
		var header journalHeader
		if err := json.Unmarshal(line, &header); err == nil && header.Version != 0 {
			journal.Cursor = header.Cursor
			journal.TailUpdateTime = header.TailUpdateTime
			journal.TailChangeID = header.TailChangeID
			continue
		}
		entry, err := decodeEntry(line)
		if err != nil {
			// 损坏的尾行（崩溃时写了半行）跳过，不整体失败。
			// 整体失败会让用户彻底无法继续同步，而丢一行只影响最后一条的回退能力。
			continue
		}
		if entry.Path == "" {
			continue
		}
		journal.Entries = append(journal.Entries, entry)
	}
	// 条目里的 changeSetId 可能比 header 里的游标更大（上次崩溃在写 header 之前）。
	// 取两者最大值：游标偏小会导致重复应用（幂等，可接受），偏大则会漏同步（不可接受）。
	if fromEntries := CursorFromEntries(journal.Entries); fromEntries > journal.Cursor {
		journal.Cursor = fromEntries
	}
	return journal, nil
}

// Save 原子重写整个 journal 文件（header + 全部条目）。
//
// 用于裁剪、回退后的重写。日常追加走 AppendEntries。
func (s *JournalStore) Save(journal *Journal) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveLocked(journal)
}

func (s *JournalStore) saveLocked(journal *Journal) error {
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o755); err != nil {
		return fmt.Errorf("mkdir journal dir: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.Path), ".journal-*.tmp")
	if err != nil {
		return fmt.Errorf("create journal temp: %w", err)
	}
	tmpName := tmp.Name()
	discard := func() {
		tmp.Close()
		os.Remove(tmpName)
	}

	encoder := json.NewEncoder(tmp)
	if err := encoder.Encode(journalHeader{Version: JournalVersion, Cursor: journal.Cursor,
		TailUpdateTime: journal.TailUpdateTime, TailChangeID: journal.TailChangeID}); err != nil {
		discard()
		return fmt.Errorf("write journal header: %w", err)
	}
	for _, entry := range journal.Entries {
		line, err := encodeEntry(entry)
		if err != nil {
			discard()
			return fmt.Errorf("encode journal entry: %w", err)
		}
		if _, err := tmp.Write(append(line, '\n')); err != nil {
			discard()
			return fmt.Errorf("write journal entry: %w", err)
		}
	}
	if err := tmp.Sync(); err != nil {
		discard()
		return fmt.Errorf("fsync journal: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("close journal temp: %w", err)
	}
	if err := os.Rename(tmpName, s.Path); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("rename journal: %w", err)
	}
	return nil
}

// AppendEntries 追加条目并更新游标，一次调用完成。
//
// 语义上等价于「追加若干 entry + 更新 header」，实现上重写整个文件：
// JSONL 的 header 在第一行，追加条目无法原地更新游标，所以游标变化时必须重写。
func (s *JournalStore) AppendEntries(journal *Journal, entries []JournalEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, entry := range entries {
		journal.Append(entry)
	}
	return s.saveLocked(journal)
}

// SizeBytes 返回 journal 文件当前大小，用于上限检查。
// 文件不存在返回 0。
func (s *JournalStore) SizeBytes() (int64, error) {
	info, err := os.Stat(s.Path)
	if err != nil {
		if isJournalAbsentError(s.Path, err) {
			return 0, nil
		}
		return 0, err
	}
	return info.Size(), nil
}

// isJournalAbsentError 统一识别 journal 文件尚未创建的错误（含父路径被普通文件占用的 ENOTDIR）。
func isJournalAbsentError(journalFilePath string, err error) bool {
	if errors.Is(err, os.ErrNotExist) || os.IsNotExist(err) {
		return true
	}
	cur := filepath.Clean(filepath.Dir(journalFilePath))
	for cur != "" && cur != "." {
		info, statErr := os.Stat(cur)
		if statErr == nil {
			return !info.IsDir()
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return false
}

// splitLines 按 \n 切分，忽略 \r。
func splitLines(raw []byte) [][]byte {
	lines := make([][]byte, 0, 16)
	start := 0
	for i := 0; i < len(raw); i++ {
		if raw[i] == '\n' {
			line := raw[start:i]
			if len(line) > 0 && line[len(line)-1] == '\r' {
				line = line[:len(line)-1]
			}
			lines = append(lines, line)
			start = i + 1
		}
	}
	if start < len(raw) {
		lines = append(lines, raw[start:])
	}
	return lines
}
