// applier_tail.go 应用"游标之内但内容/状态变了"的文件（尾巴行）。
//
// 为什么不能复用 Apply：Apply 的循环里有 `if set.ChangeSetID <= Journal.Cursor
// { continue }` —— 那正是幂等判据。尾巴行的 change_set_id 恒小于等于游标
// （它们属于早已应用过的集合），拿它们当 change-set 投进去会被整体跳过，
// 表现为"网页显示同步完成，但文件没更新"。
//
// 所以这里单独一条路径：共用判定、合并、分片写入，但**不推进游标**。
// 游标仍由 Apply 按 change-set 推进；尾巴行的 journal 条目保留真实
// changeSetID（<= 游标），因此 Append 里的"只增不减"不会把它算成新进度。
package applier

import (
	"sort"
	"time"
)

// ApplyTail 应用尾巴文件，不推进游标。
//
// 返回的 BatchResult.Cursor 恒等于调用前的游标：尾巴行的语义是
// "同一批内容的新状态"，不是"新的进度"。
func (b *BatchApplier) ApplyTail(files []ChangeFile) BatchResult {
	result := BatchResult{}
	if len(files) == 0 {
		result.Cursor = b.Journal.Cursor
		return result
	}
	limits := b.Limits.Normalize()
	policy := b.Policy
	if policy != PolicyStrict && policy != PolicySkip && policy != PolicyOverwrite {
		policy = PolicyStrict
	}

	// 按 changeSetID 升序：同路径多行时，后写的必须是服务端顺序里更晚的那条。
	ordered := append([]ChangeFile(nil), files...)
	sort.SliceStable(ordered, func(i, j int) bool {
		return ordered[i].ChangeSetID < ordered[j].ChangeSetID
	})

	local := newLocalView(b.Applier, b.Journal)
	precreateDirs(b.Applier.Root, []ChangeSet{{Files: ordered}})
	local.ResetBaseline()
	progress := newProgressCounter(len(ordered), b.OnProgress)

	verifyStart := time.Now()
	plan := b.planChangeSet(ChangeSet{ChangeSetID: b.Journal.Cursor, Files: ordered},
		local, policy, limits)
	result.VerifyTime += time.Since(verifyStart)
	result.Conflicts = plan.conflicts
	result.Skipped = plan.skipped
	progress.add(lastPathOf(plan.skipped, plan.conflicts), b.Journal.Cursor,
		len(plan.skipped)+len(plan.conflicts))
	for _, step := range plan.steps {
		result.Steps = append(result.Steps, AppliedStep{
			Path:        step.path,
			ChangeID:    step.changeID,
			ChangeSetID: step.changeSetID,
			Op:          step.op,
			Overwritten: step.overwritten,
		})
	}
	if plan.blocked || len(plan.steps) == 0 {
		result.Cursor = b.Journal.Cursor
		return result
	}

	writeSteps, _ := coalesceSteps(plan.steps)
	progress.add("", b.Journal.Cursor, len(plan.steps)-coveredEntries(writeSteps))
	applyStart := time.Now()
	failures := b.applySharded(writeSteps, limits, progress)
	result.ApplyTime += time.Since(applyStart)
	if len(failures) > 0 {
		result.Failures = failures
		result.Cursor = b.Journal.Cursor
		return result
	}
	for _, step := range writeSteps {
		entry := journalEntryOf(step)
		b.Journal.Append(entry)
		result.JournalEntries = append(result.JournalEntries, entry)
		result.Applied++
	}
	result.Cursor = b.Journal.Cursor
	return result
}
