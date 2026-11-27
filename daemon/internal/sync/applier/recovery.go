// recovery.go 识别并处理「上次同步没有正常结束」的残留状态。
//
// 场景（FR-C-06）：写盘过程中进程被杀 / 断电。重启后磁盘上可能是：
//   - 全部文件都写好了，但游标没来得及推进 → 应该推进游标，不重写
//   - 写了一半 → 应该让用户选择「续传」还是「回退」，不得自动覆盖
//   - 临时文件残留 → 必须清理
//
// 为什么不能自动回退：用户可能已经打开了编辑器、改了文件。
// 自动回退会覆盖这些修改。自动"继续"则可能把用户改过的文件当成"已写"跳过。
// 两种情况都需要一次明确的判断依据，而不是猜。
package applier

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/journal"
)

// RecoveryState 描述上次同步的残留状态。
type RecoveryState string

const (
	// RecoveryClean 没有残留：journal 为空或全部已确认。
	RecoveryClean RecoveryState = "clean"
	// RecoveryCompleted 文件都写好了，只是游标没推进。
	// 处理：直接推进游标，不重写任何文件。
	RecoveryCompleted RecoveryState = "completed"
	// RecoveryPartial 只写了一部分。
	// 处理：不自动决定，向用户报告并给出两个选项。
	RecoveryPartial RecoveryState = "partial"
	// RecoveryUnverifiable 无法判断（文件读不到等）。
	// 处理：提示用户手动确认，不得自动覆盖。
	RecoveryUnverifiable RecoveryState = "unverifiable"
)

// RecoveryReport 是恢复检测的结果。
type RecoveryReport struct {
	State RecoveryState
	// PendingEntries journal 里尚未被游标确认的条目数。
	PendingEntries int
	// VerifiedEntries 已验证内容仍在位的条目数。
	VerifiedEntries int
	// DriftedPaths 内容已变（被用户或其它程序改过）的路径。
	DriftedPaths []string
	// MissingPaths journal 记录存在但磁盘上已消失的路径。
	MissingPaths []string
	// TempFilesRemoved 本次清理的临时文件数。
	TempFilesRemoved int
	// JournalCursor journal 记录的游标。
	JournalCursor int64
	// MaxAppliedChangeSet journal 条目里的最大 change-set id。
	MaxAppliedChangeSet int64
}

// NeedsAttention 表示需要用户介入。
func (r RecoveryReport) NeedsAttention() bool {
	return r.State == RecoveryPartial || r.State == RecoveryUnverifiable
}

// Describe 生成面向用户的说明。
func (r RecoveryReport) Describe() string {
	switch r.State {
	case RecoveryClean:
		return "没有未完成的同步。"
	case RecoveryCompleted:
		return fmt.Sprintf("上次同步的 %d 个文件已全部写入，只是进度未确认；已自动补记游标。",
			r.VerifiedEntries)
	case RecoveryPartial:
		return fmt.Sprintf("上次同步未完成：%d 条记录中 %d 条内容仍在位，%d 条已被修改，%d 条已消失。"+
			"请选择「继续同步」或「回退到同步前」。",
			r.PendingEntries, r.VerifiedEntries, len(r.DriftedPaths), len(r.MissingPaths))
	default:
		return fmt.Sprintf("上次同步的残留状态无法判断（%d 条记录）。请手动确认后再同步。",
			r.PendingEntries)
	}
}

// DetectRecovery 检测上次同步的残留状态，并清理临时文件。
//
// 只读 + 清理临时文件，**不修改任何用户文件**，也不推进游标——
// 推进游标必须由调用方在看清报告后显式决定（用 CommitRecovery）。
func (b *BatchApplier) DetectRecovery() RecoveryReport {
	report := RecoveryReport{State: RecoveryClean, JournalCursor: b.Journal.Cursor}

	// 临时文件残留是中断的直接证据，无论条目状态如何都先清掉。
	// 生产环境里这些文件不可能有用户价值（前缀是我们的）。
	if removed, err := b.Applier.CleanTempFiles(); err == nil {
		report.TempFilesRemoved = removed
	}

	entries := b.Journal.Entries
	if len(entries) == 0 {
		return report
	}

	// 哪些条目属于"未确认"：change-set id 大于游标的条目。
	// 游标是"连续完整应用的最后一个集合"，比它大的都还没被确认。
	var pending []journal.JournalEntry
	for _, entry := range entries {
		if entry.ChangeSetID > b.Journal.Cursor {
			pending = append(pending, entry)
		}
		if entry.ChangeSetID > report.MaxAppliedChangeSet {
			report.MaxAppliedChangeSet = entry.ChangeSetID
		}
	}
	if len(pending) == 0 {
		return report // 全部已确认，状态干净
	}
	report.PendingEntries = len(pending)

	unreadable := 0
	for _, entry := range pending {
		content, exists, err := b.Applier.Read(entry.Path)
		if err != nil {
			unreadable++
			continue
		}
		if !exists {
			if entry.AppliedExisted {
				report.MissingPaths = append(report.MissingPaths, entry.Path)
			} else {
				report.VerifiedEntries++ // 应用后本就不存在，符合预期
			}
			continue
		}
		if !entry.AppliedExisted {
			report.DriftedPaths = append(report.DriftedPaths, entry.Path)
			continue
		}
		if string(content) == journal.DerefString(entry.AppliedContent) {
			report.VerifiedEntries++
		} else {
			report.DriftedPaths = append(report.DriftedPaths, entry.Path)
		}
	}

	switch {
	case unreadable > 0:
		report.State = RecoveryUnverifiable
	case len(report.DriftedPaths) == 0 && len(report.MissingPaths) == 0:
		// 所有未确认条目都还在位：说明文件写完了，只是游标没推进。
		report.State = RecoveryCompleted
	default:
		report.State = RecoveryPartial
	}
	return report
}

// CommitRecovery 在 RecoveryCompleted 状态下补记游标。
//
// 只允许在状态为 completed 时调用：其它状态下推进游标会让"未写入的文件"
// 被永久跳过（游标是幂等判据，推进了就再也不会重试）。
func (b *BatchApplier) CommitRecovery(report RecoveryReport) error {
	if report.State != RecoveryCompleted {
		return fmt.Errorf("拒绝在 %s 状态下推进游标：只有 completed 可以", report.State)
	}
	if report.MaxAppliedChangeSet <= b.Journal.Cursor {
		return nil
	}
	b.Journal.Cursor = report.MaxAppliedChangeSet
	return nil
}

// TempFilePattern 是写入临时文件的命名前缀，供清理与诊断使用。
const TempFilePattern = ".labex-"

// IsTempFileName 判断文件名是否是写入临时文件。
func IsTempFileName(name string) bool {
	return len(name) > len(TempFilePattern) &&
		name[:len(TempFilePattern)] == TempFilePattern &&
		filepath.Ext(name) == ".tmp"
}

var _ = os.ErrNotExist
