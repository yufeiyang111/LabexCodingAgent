// journal.go 记录已应用的同步条目，并据此生成逆操作。
//
// 回退 = 逆序重放逆操作。本文件只处理内存结构（追加、裁剪、生成逆操作），
// 持久化在 journalstore.go，内容压缩在 journalcodec.go。
//
// 与浏览器版 frontend/src/composables/sync/syncJournal.js 语义对应，
// 差异只有一处：浏览器版把 journal 存成单个 JSON 文档（IndexedDB 的 put 是
// 整体替换），daemon 用 JSONL——崩溃时最多丢最后一行，而不是整个文件。
package journal

import "sort"

// JournalVersion 与浏览器版保持一致。
const JournalVersion = 1

// JournalEntry 是一条已应用的变更，可逆。
type JournalEntry struct {
	ChangeID        string  `json:"changeId"`
	ChangeSetID     int64   `json:"changeSetId"`
	Path            string  `json:"path"`
	Op              string  `json:"op"` // write | delete
	Content         *string `json:"content,omitempty"`
	PreviousContent *string `json:"previousContent"`
	PreviousExisted bool    `json:"previousExisted"`
	AppliedContent  *string `json:"appliedContent"`
	AppliedExisted  bool    `json:"appliedExisted"`
	Overwritten     bool    `json:"overwritten"`
	AppliedAt       int64   `json:"appliedAt"`
	ProjectID       *int64  `json:"projectId"`
}

// RollbackStep 是一次回退要执行的动作。
type RollbackStep struct {
	Path    string
	Op      string // write | delete
	Content []byte
	From    string // 对应的 changeId，便于定位
}

// Journal 是内存中的完整 journal。
type Journal struct {
	// Entries 按应用顺序排列（最旧的在前）。
	Entries []JournalEntry
	// Cursor 是已确认应用的最后一个 change-set id。
	Cursor int64
	// TailUpdateTime / TailChangeID 是"尾巴扫描"的续拉点（B1 的第二条进度线）。
	//
	// 为什么必须单独存：尾巴行描述的是"游标之内、但状态或内容变了"的文件
	// （网页上 undo/reject 一个旧变更就属于这类）。它们的 change_set_id <= Cursor，
	// 只靠 Cursor 永远发现不了。丢了这两个值，本地就会停在旧内容上，
	// 而网页显示"已同步"。
	TailUpdateTime string
	TailChangeID   string
}

// NewJournal 创建空 journal。
func NewJournal() *Journal {
	return &Journal{Entries: nil, Cursor: 0}
}

// CursorFromEntries 从条目推算游标：取最大 changeSetId。
// 用于回退后重新计算，避免游标指向已被撤销的集合。
func CursorFromEntries(entries []JournalEntry) int64 {
	var max int64
	for _, entry := range entries {
		if entry.ChangeSetID > max {
			max = entry.ChangeSetID
		}
	}
	return max
}

// Append 追加一条条目。游标只增不减。
func (j *Journal) Append(entry JournalEntry) {
	j.Entries = append(j.Entries, entry)
	if entry.ChangeSetID > j.Cursor {
		j.Cursor = entry.ChangeSetID
	}
}

// BuildRollbackSteps 逆序生成逆操作：最近应用的先回退。
//
// limit <= 0 表示回退全部。返回顺序即执行顺序（已逆序）。
func BuildRollbackSteps(journal *Journal, limit int) []RollbackStep {
	if journal == nil {
		return nil
	}
	entries := journal.Entries
	count := len(entries)
	if limit > 0 && limit < count {
		entries = entries[count-limit:]
	}

	steps := make([]RollbackStep, 0, len(entries))
	for index := len(entries) - 1; index >= 0; index-- {
		entry := entries[index]
		if entry.Op == "delete" {
			// 之前的删除操作：回退 = 恢复 previousContent（若此前不存在则无需动作）。
			if !entry.PreviousExisted {
				continue
			}
			steps = append(steps, RollbackStep{
				Path:    entry.Path,
				Op:      "write",
				Content: []byte(DerefString(entry.PreviousContent)),
				From:    entry.ChangeID,
			})
			continue
		}
		if entry.PreviousExisted {
			steps = append(steps, RollbackStep{
				Path:    entry.Path,
				Op:      "write",
				Content: []byte(DerefString(entry.PreviousContent)),
				From:    entry.ChangeID,
			})
		} else {
			steps = append(steps, RollbackStep{
				Path: entry.Path,
				Op:   "delete",
				From: entry.ChangeID,
			})
		}
	}
	return steps
}

// MarkRolledBack 裁剪 journal：被回退的条目移出，游标随之重算。
func (j *Journal) MarkRolledBack(count int) {
	if j == nil || count <= 0 {
		return
	}
	keep := len(j.Entries) - count
	if keep < 0 {
		keep = 0
	}
	j.Entries = j.Entries[:keep]
	j.Cursor = CursorFromEntries(j.Entries)
}

// Paths 返回 journal 里出现过的所有路径（去重）。
// 用途：判定「本地缺失」是用户删除还是从未交付过。
func (j *Journal) Paths() map[string]struct{} {
	out := make(map[string]struct{}, len(j.Entries))
	if j == nil {
		return out
	}
	for _, entry := range j.Entries {
		out[entry.Path] = struct{}{}
	}
	return out
}

// Trim 按条目数与字节上限裁剪最旧的条目。
//
// 从最旧开始删：最新的条目是回退时最先需要的，删旧的损失最小。
// 返回被删除的条目数。
func (j *Journal) Trim(maxEntries int, maxBytes int64) int {
	if j == nil || len(j.Entries) == 0 {
		return 0
	}
	removed := 0
	if maxEntries > 0 && len(j.Entries) > maxEntries {
		excess := len(j.Entries) - maxEntries
		j.Entries = j.Entries[excess:]
		removed += excess
	}
	// 字节上限：估算后继续从头部删。
	if maxBytes > 0 {
		for len(j.Entries) > 0 && j.approximateBytes() > maxBytes {
			j.Entries = j.Entries[1:]
			removed++
		}
	}
	if removed > 0 {
		j.Cursor = CursorFromEntries(j.Entries)
	}
	return removed
}

// approximateBytes 估算 journal 序列化后的字节数。
//
// 不精确序列化：这里只需要一个上界量级，精确计算会让裁剪本身变成瓶颈。
// 内容按压缩后的比例估算（实测约 38%），否则裁剪会在远未到上限时就触发。
func (j *Journal) approximateBytes() int64 {
	const compressionRatio = 0.38
	var total int64
	for _, entry := range j.Entries {
		total += int64(len(entry.Path) + len(entry.ChangeID) + 160)
		total += int64(float64(len(DerefString(entry.Content))) * compressionRatio)
		total += int64(float64(len(DerefString(entry.PreviousContent))) * compressionRatio)
		total += int64(float64(len(DerefString(entry.AppliedContent))) * compressionRatio)
	}
	return total
}

// sortedPaths 返回排序后的路径列表，便于测试与日志稳定输出。
func sortedPaths(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for path := range set {
		out = append(out, path)
	}
	sort.Strings(out)
	return out
}

// DerefString 安全解引用可空字符串，nil 时返回空串。
func DerefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// StringPtr 便于构造可空字符串。
func StringPtr(value string) *string {
	return &value
}
