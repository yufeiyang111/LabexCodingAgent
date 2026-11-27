// rollback.go 把已应用的变更整体撤回。
//
// 流程（FR-C-05）：
//  1. 生成逆操作（逆序）
//  2. **整体预检**：逐条读磁盘，与 applied_content 比对；任一条不符 → 零写入失败
//  3. 全部通过才执行逆操作
//  4. 全部成功才裁剪 journal
//
// 「整体预检才动第一个文件」是硬要求：回退到一半发现不能退，比不回退更糟——
// 目录会停在一个既不是同步前也不是同步后的状态，而且用户没有额外信息判断该做什么。
package applier

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/journal"
)

// ErrRollbackPreflight 表示预检失败：磁盘内容与 journal 记录不符。
var ErrRollbackPreflight = errors.New("rollback preflight failed")

// RollbackMismatch 是一条内容不匹配的记录。
type RollbackMismatch struct {
	Path     string
	Expected string // journal 记录的应用后内容（摘要描述）
	Actual   string // 磁盘当前内容（摘要描述）
	Reason   string // missing-file / content-changed / unreadable
}

// RollbackResult 是一次回退的结果。
type RollbackResult struct {
	// RolledBack 实际撤回的步骤数。
	RolledBack int
	// Mismatches 预检发现的不匹配（非空表示零写入失败）。
	Mismatches []RollbackMismatch
	// Failures 执行期的失败（预检通过后仍可能因 IO 出错）。
	Failures []ApplyFailure
	// JournalTrimmed 是否已裁剪 journal。
	JournalTrimmed bool
}

// Rollback 执行回退。limit <= 0 表示撤回全部。
//
// 返回的 result 在预检失败时 Mismatches 非空、RolledBack 为 0，且**没有动过任何文件**。
func (b *BatchApplier) Rollback(limit int) (RollbackResult, error) {
	steps := journal.BuildRollbackSteps(b.Journal, limit)
	if len(steps) == 0 {
		return RollbackResult{}, nil
	}

	// 阶段一：整体预检。任何一条不匹配都不写盘。
	mismatches := b.preflightRollback(steps)
	if len(mismatches) > 0 {
		return RollbackResult{Mismatches: mismatches}, fmt.Errorf(
			"%w: %d 个文件与 journal 记录不符，未做任何修改", ErrRollbackPreflight, len(mismatches))
	}

	// 阶段二：逆序执行。steps 已经是逆序。
	result := RollbackResult{}
	for _, step := range steps {
		if err := b.applyOne(rollbackStepToPlanned(step)); err != nil {
			result.Failures = append(result.Failures, ApplyFailure{Path: step.Path, Err: err})
			// 中途失败：保留 journal 不裁剪，用户可重试。
			return result, fmt.Errorf("回退在 %s 失败：%w", step.Path, err)
		}
		result.RolledBack++
	}

	// 阶段三：全部成功才裁剪。
	b.Journal.MarkRolledBack(len(steps))
	result.JournalTrimmed = true
	return result, nil
}

// preflightRollback 逐条校验磁盘内容仍是「我们写下去的那份」。
//
// 用 applied_content 而不是 previous_content 比对：前者是我们写入的痕迹，
// 能证明"这个文件没被别人改过"。用 previous 比对会把"用户改了文件但恰好改回原样"
// 也放过去，然后被回退覆盖。
func (b *BatchApplier) preflightRollback(steps []journal.RollbackStep) []RollbackMismatch {
	mismatches := make([]RollbackMismatch, 0)
	for _, step := range steps {
		// 找出这一步对应的 journal 条目，拿 applied 状态比对。
		entry, ok := b.findEntry(step)
		if !ok {
			continue // 没有条目就不校验（理论上不会发生）
		}

		content, exists, err := b.Applier.Read(entry.Path)
		if err != nil {
			mismatches = append(mismatches, RollbackMismatch{
				Path: entry.Path, Reason: "unreadable", Actual: err.Error(),
			})
			continue
		}
		if exists != entry.AppliedExisted {
			reason := "missing-file"
			if exists {
				reason = "unexpected-file"
			}
			mismatches = append(mismatches, RollbackMismatch{
				Path: entry.Path, Reason: reason,
				Expected: existedText(entry.AppliedExisted),
				Actual:   existedText(exists),
			})
			continue
		}
		if !entry.AppliedExisted {
			continue // 应用后本就不存在，无需比对内容
		}
		if string(content) != journal.DerefString(entry.AppliedContent) {
			mismatches = append(mismatches, RollbackMismatch{
				Path: entry.Path, Reason: "content-changed",
				Expected: summarize(journal.DerefString(entry.AppliedContent)),
				Actual:   summarize(string(content)),
			})
		}
	}
	return mismatches
}

// findEntry 找到与回退步骤对应的 journal 条目。
// 按 (path, changeId) 匹配：同一路径可能有多条，changeId 是唯一定位符。
func (b *BatchApplier) findEntry(step journal.RollbackStep) (journal.JournalEntry, bool) {
	for index := len(b.Journal.Entries) - 1; index >= 0; index-- {
		entry := b.Journal.Entries[index]
		if entry.Path == step.Path && entry.ChangeID == step.From {
			return entry, true
		}
	}
	return journal.JournalEntry{}, false
}

// rollbackStepToPlanned 把回退步骤转成可执行步骤。
func rollbackStepToPlanned(step journal.RollbackStep) plannedStep {
	return plannedStep{
		path:    step.Path,
		op:      step.Op,
		content: step.Content,
	}
}

func existedText(exists bool) string {
	if exists {
		return "存在"
	}
	return "不存在"
}

// summarize 生成内容摘要，避免在错误信息里塞入整个文件。
func summarize(content string) string {
	if len(content) <= 64 {
		return content
	}
	return fmt.Sprintf("%s…（共 %d 字节，sha256=%s）",
		content[:32], len(content), contentHash([]byte(content))[:16])
}

// contentHash 计算 SHA-256，用于日志与错误信息中的内容摘要。
// 不作为判定依据——判定用完整内容比对，哈希只用于让人看懂"哪里不一样"。
func contentHash(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}
