// coalesce.go 把计划步骤按路径合并成「最终只写一次」的写盘计划。
//
// 为什么需要：同一次同步里同一文件常被改多次（Agent 连续编辑），
// 中间版本对本地没有任何价值——写 v1、v2 再写 v3，最终只有 v3 留在盘上。
// 不合并的代价是实打实的：浏览器版 45 个小文件曾因此耗时约 5 分钟。
//
// 规则与 frontend/src/composables/sync/syncStepCoalescing.js 逐条一致。
package applier

// coalesceSteps 合并同路径步骤。
//
// 规则：
//   - 基态取**第一个**步骤的 baseline（同步前的真实状态）
//   - 目标取**最后一个**步骤的 op/content（最终落盘状态）
//   - 首个是「新建」且最后是「删除」→ 净效果为零，整条移除
//   - coalescedCount 记录这条合并覆盖了几条原始变更
//
// 返回 (合并后的步骤, 被移除的原始变更数)。
func coalesceSteps(steps []plannedStep) ([]plannedStep, int) {
	if len(steps) == 0 {
		return nil, 0
	}
	type merged struct {
		step  plannedStep
		count int
	}
	byPath := make(map[string]*merged, len(steps))
	order := make([]string, 0, len(steps))

	for _, step := range steps {
		existing, ok := byPath[step.path]
		if !ok {
			copied := step
			byPath[step.path] = &merged{step: copied, count: 1}
			order = append(order, step.path)
			continue
		}
		// 基态永远来自第一次变更之前；目标取最后一次。
		existing.step = plannedStep{
			path:            step.path,
			changeID:        step.changeID,
			changeSetID:     step.changeSetID,
			op:              step.op,
			content:         step.content,
			previousContent: existing.step.previousContent,
			previousExisted: existing.step.previousExisted,
			baselineContent: existing.step.baselineContent,
			baselineExisted: existing.step.baselineExisted,
			overwritten:     existing.step.overwritten || step.overwritten,
		}
		existing.count++
	}

	out := make([]plannedStep, 0, len(order))
	removed := 0
	for _, path := range order {
		item := byPath[path]
		// 同步前不存在、同步后也不存在：净效果为零，不产生任何磁盘操作。
		if !item.step.baselineExisted && item.step.op == "delete" {
			removed += item.count
			continue
		}
		item.step.coalescedCount = item.count
		out = append(out, item.step)
	}
	removed += len(steps) - len(order)
	return out, removed
}
