// applier_batch.go 把「一批 change-set」落到磁盘。
//
// 两阶段（design §5.2）：
//  1. 判定阶段（串行）：读本地 → verdict → 收集可写步骤。必须串行，因为
//     同一路径的多次修改要按序串联，后一步的"基"是前一步的结果。
//  2. 写入阶段（按路径分片并行）：同一路径固定落同一 shard，天然串行；
//     不同路径并行重叠 I/O 等待。
//
// 为什么分两阶段：S0 实测写入阶段 64% 的时间耗在 close() 的刷盘等待上，
// 而判定阶段是 CPU + 读混合。拆开之后写入才能并行，同时保持"先判定后写入"。
//
// 本文件只做编排；本地视图在 localview.go，合并规则在 coalesce.go，
// 分片执行在 shard.go。
package applier

import (
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/journal"
)

// Apply 执行两阶段应用。
//
// 返回的 BatchResult 总是非 nil：即使中途失败，调用方也需要知道哪些文件
// 已经写盘（用于 journal 持久化），否则崩溃后无法回退。
func (b *BatchApplier) Apply(changeSets []ChangeSet) BatchResult {
	limits := b.Limits.Normalize()
	policy := b.Policy
	if policy != PolicyStrict && policy != PolicySkip && policy != PolicyOverwrite {
		policy = PolicyStrict // 非法策略回落 strict（FR-C-02）
	}

	result := BatchResult{}
	// 按 changeSetID 升序：服务端顺序即权威顺序，不依赖输入顺序。
	sets := append([]ChangeSet(nil), changeSets...)
	sort.Slice(sets, func(i, j int) bool { return sets[i].ChangeSetID < sets[j].ChangeSetID })

	local := newLocalView(b.Applier, b.Journal)

	// 每批预建目录：并发 MkdirAll 同名目录在 Windows 上会偶发冲突，
	// 且重复检查已存在目录本身有成本（S0 实测 73 次 MkdirAll 占 3%）。
	precreateDirs(b.Applier.Root, sets)

	// completedSets 记录"可以推进游标"的集合：写盘成功、全 skip、或净效果为零。
	completedSets := make([]int64, 0, len(sets))
	progress := newProgressCounter(totalEntries(sets), b.OnProgress)

	for _, set := range sets {
		// 幂等：已经应用过的集合直接跳过（FR-I-02）。
		if set.ChangeSetID <= b.Journal.Cursor {
			completedSets = append(completedSets, set.ChangeSetID)
			progress.add("", set.ChangeSetID, len(set.Files))
			continue
		}

		// baseline 按 change-set 重置：journal 每条记录对应一条可独立回退的
		// 变更，所以记的必须是"这个集合开始前"的内容。若不重置，两个集合
		// 改同一文件时第二条会记成批次开始前的内容，回退 1 步会退过头。
		local.ResetBaseline()

		verifyStart := time.Now()
		plan := b.planChangeSet(set, local, policy, limits)
		result.VerifyTime += time.Since(verifyStart)
		result.Conflicts = append(result.Conflicts, plan.conflicts...)
		result.Skipped = append(result.Skipped, plan.skipped...)
		// 跳过与冲突在判定阶段就已"处理完"：它们不会再产生磁盘操作，
		// 现在就记进度，否则进度会等写入阶段结束才跳一下。
		progress.add(lastPathOf(plan.skipped, plan.conflicts), set.ChangeSetID,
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

		if plan.blocked {
			// strict 策略下冲突会阻断整个集合；不推进游标，后续集合也不再处理。
			break
		}
		if len(plan.steps) == 0 {
			// 全部跳过（already-applied / excluded / rejected 等）：集合算完整应用。
			completedSets = append(completedSets, set.ChangeSetID)
			continue
		}

		// 合并同路径的多次变更：中间版本写下去没有任何价值。
		writeSteps, _ := coalesceSteps(plan.steps)
		// 净效果为零的条目（新建又删除）在这里就算处理完。
		// 不能用 coalesceSteps 返回的 removed：它把"被合并掉的中间版本"也算进去了，
		// 而那些条目由存活步骤的 coalescedCount 记账，两边都记会重复。
		progress.add("", set.ChangeSetID, len(plan.steps)-coveredEntries(writeSteps))

		applyStart := time.Now()
		failures := b.applySharded(writeSteps, limits, progress)
		result.ApplyTime += time.Since(applyStart)
		if len(failures) > 0 {
			result.Failures = append(result.Failures, failures...)
			// 任一文件失败 → 该集合不完整 → 游标不推进（FR-I-01）。
			break
		}

		// 写入成功后才记 journal：顺序不可颠倒，否则会出现
		// 「文件已改但无回退依据」。
		for _, step := range writeSteps {
			entry := journalEntryOf(step)
			b.Journal.Append(entry)
			result.JournalEntries = append(result.JournalEntries, entry)
			result.Applied++
		}
		completedSets = append(completedSets, set.ChangeSetID)
	}

	// 游标只能停在"从前往后连续完整"的集合上。
	//
	// 判据是 completedSets 而不是写入条数：一个集合算「完整」有三种情况——
	//   1. 全部文件写盘成功
	//   2. 全部文件被 skip（already-applied / excluded / rejected 等）
	//   3. 合并后净效果为零（新建又删除）
	// 三种都不该阻止游标推进，否则会永久重试同一个集合。
	// 唯一阻止推进的是「冲突阻断」与「写盘失败」，它们都不会进入 completedSets。
	completed := make(map[int64]struct{}, len(completedSets))
	for _, id := range completedSets {
		completed[id] = struct{}{}
	}
	for _, set := range sets {
		if _, ok := completed[set.ChangeSetID]; !ok {
			break
		}
		if set.ChangeSetID > b.Journal.Cursor {
			b.Journal.Cursor = set.ChangeSetID
		}
	}
	result.CompletedChangeSets = completedSets
	result.Cursor = b.Journal.Cursor
	return result
}

// planChangeSet 串行判定一个 change-set 的全部文件。
func (b *BatchApplier) planChangeSet(set ChangeSet, local *localView, policy string, limits Limits) changeSetPlan {
	plan := changeSetPlan{total: len(set.Files)}
	conflictPaths := make(map[string]struct{})

	// 同一路径在服务端常有多行变更（create + 多次 modify）。
	// 冲突按路径去重：保留最先出现的判定，它是"为什么写不了"的根因。
	recordConflict := func(path string, reason ConflictReason) {
		if _, seen := conflictPaths[path]; seen {
			return
		}
		conflictPaths[path] = struct{}{}
		plan.conflicts = append(plan.conflicts, Conflict{Path: path, Reason: reason})
	}

	for _, file := range set.Files {
		// 状态过滤：未批准/已撤回/执行失败的变更不得写盘。
		if file.Status == "rejected" || file.Status == "undone" || file.Status == "failed" {
			plan.skipped = append(plan.skipped, Skip{Path: file.Path, Reason: "status:" + file.Status})
			continue
		}
		if file.Path == "" {
			plan.skipped = append(plan.skipped, Skip{Path: file.Path, Reason: "invalid-path"})
			continue
		}
		// 二进制内容不写盘：服务端存的是有损文本，写下去就是损坏文件。
		// 必须排在 classify 之前，否则本地恰好已有同文本时会走 already-applied，
		// 看起来"同步成功"，实际上这个路径从来没被正确落过。
		if file.ChangeType != "delete" && IsBinaryContent(file.AfterContent) {
			plan.skipped = append(plan.skipped, Skip{Path: file.Path, Reason: string(SkipBinaryContent)})
			continue
		}

		state, err := local.Get(file.Path)
		if err != nil {
			// 读不到本地状态不是冲突，是不可判断；任何策略都不得绕过。
			recordConflict(file.Path, ReasonProbeUnknown)
			plan.blocked = true
			continue
		}

		verdict := ClassifyFile(FileEntry{
			ChangeType:      file.ChangeType,
			BeforeExisted:   file.BeforeExisted,
			BeforeContent:   file.BeforeContent,
			AfterContent:    file.AfterContent,
			BeforeTruncated: file.BeforeTruncated,
			AfterTruncated:  file.AfterTruncated,
		}, state)

		switch verdict.Kind {
		case KindSkip:
			plan.skipped = append(plan.skipped, Skip{Path: file.Path, Reason: verdict.Reason})
		case KindConflict:
			// overwrite 策略绕过冲突，但 probe-unknown 例外（无法判断就不写）。
			if policy == PolicyOverwrite && verdict.Reason != string(ReasonProbeUnknown) {
				step := buildStep(file, state, local.Baseline(file.Path), true)
				plan.steps = append(plan.steps, step)
				local.RecordApplied(step)
				continue
			}
			recordConflict(file.Path, ConflictReason(verdict.Reason))
			if policy == PolicySkip {
				plan.skipped = append(plan.skipped, Skip{Path: file.Path, Reason: "conflict:" + verdict.Reason})
			}
			if policy == PolicyStrict {
				plan.blocked = true
			}
		case KindStep:
			step := buildStep(file, state, local.Baseline(file.Path), false)
			plan.steps = append(plan.steps, step)
			// 判定阶段也要写回视图：同一批次里同一路径可能有多条变更
			// （create + 多次 modify），后一条的"基"必须是前一条的目标，
			// 否则每条都拿初始探针判定——第二条会被误判成 content-drift。
			local.RecordApplied(step)
		}
	}
	return plan
}

// buildStep 由判定结果构造写入步骤。
func buildStep(file ChangeFile, state, baseline LocalState, overwritten bool) plannedStep {
	step := plannedStep{
		path:            file.Path,
		changeID:        file.ChangeID,
		changeSetID:     file.ChangeSetID,
		previousExisted: state.Exists,
		previousContent: state.Content,
		baselineExisted: baseline.Exists,
		baselineContent: baseline.Content,
		overwritten:     overwritten,
	}
	if file.ChangeType == "delete" {
		step.op = "delete"
	} else {
		step.op = "write"
		step.content = []byte(journal.DerefString(file.AfterContent))
	}
	return step
}

// journalEntryOf 把写入步骤转成 journal 条目。
//
// 记录的是 **baseline**（批次开始前的状态），不是 previous：
// 回退的目标是把目录恢复成同步开始前的样子。同一批次里同一路径可能被
// 判定多次，previous 会逐次更新成"上一步的结果"，用它会退回到中间版本。
func journalEntryOf(step plannedStep) journal.JournalEntry {
	entry := journal.JournalEntry{
		ChangeID:        step.changeID,
		ChangeSetID:     step.changeSetID,
		Path:            step.path,
		Op:              step.op,
		PreviousContent: step.baselineContent,
		PreviousExisted: step.baselineExisted,
		Overwritten:     step.overwritten,
	}
	if step.op == "delete" {
		entry.AppliedExisted = false
		entry.AppliedContent = nil
	} else {
		content := string(step.content)
		entry.AppliedExisted = true
		entry.AppliedContent = &content
		// content 与 appliedContent 在写入场景下恒等，只保留一份（与 JS 版一致）。
		entry.Content = nil
	}
	return entry
}

// precreateDirs 在批次开始前建好所有父目录。
// 目录创建不计入文件计数（FR-W-04），失败留给单文件写入时报错。
func precreateDirs(root string, sets []ChangeSet) {
	seen := make(map[string]struct{}, 32)
	for _, set := range sets {
		for _, file := range set.Files {
			clean, err := SafeRelPath(file.Path)
			if err != nil {
				continue
			}
			dir := filepath.Dir(clean)
			if _, ok := seen[dir]; ok {
				continue
			}
			seen[dir] = struct{}{}
			_ = os.MkdirAll(filepath.Join(root, dir), 0o755)
		}
	}
}

// totalEntries 是进度分母：包内原始文件条目数（含已应用、跳过、冲突）。
func totalEntries(sets []ChangeSet) int {
	total := 0
	for _, set := range sets {
		total += len(set.Files)
	}
	return total
}

// coveredEntries 是合并后步骤覆盖的原始条目数。
func coveredEntries(steps []plannedStep) int {
	total := 0
	for _, step := range steps {
		total += countOf(step)
	}
	return total
}

// lastPathOf 取最后一个被判定为跳过/冲突的路径，作为进度里的"当前文件"。
func lastPathOf(skipped []Skip, conflicts []Conflict) string {
	if n := len(skipped); n > 0 {
		return skipped[n-1].Path
	}
	if n := len(conflicts); n > 0 {
		return conflicts[n-1].Path
	}
	return ""
}
