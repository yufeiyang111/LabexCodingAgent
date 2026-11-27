// progress.go 把"处理了几个文件条目"累计成进度事件（FR-P-02）。
//
// 单独一个类型而不是在 Apply 里放个整数：累计要跨多个分片 goroutine，
// 而分片写入是并发的（shard.go）。累计本身必须是原子的，否则两条分片
// 同时 +1 会丢一次计数，进度条就永远到不了 total。
package applier

import "sync/atomic"

// progressCounter 累计已处理条目并发出进度事件。零值不可用，用 newProgressCounter。
type progressCounter struct {
	total     int
	processed atomic.Int64
	notify    func(ProgressEvent)
}

// newProgressCounter 创建计数器。notify 为 nil 时所有 add 都是空操作——
// 回退、诊断等不需要进度的调用方不必关心这个参数。
func newProgressCounter(total int, notify func(ProgressEvent)) *progressCounter {
	return &progressCounter{total: total, notify: notify}
}

// add 累加 count 个已处理条目并通知。
//
// count 用 coalescedCount 而不是 1：同一路径的多条变更合并成一次写入，
// 进度分母按原始条目算，合并步骤要一次记满，否则进度会停在半路。
func (p *progressCounter) add(path string, changeSetID int64, count int) {
	if p == nil || p.notify == nil || count <= 0 {
		return
	}
	done := int(p.processed.Add(int64(count)))
	p.notify(ProgressEvent{Applied: done, Total: p.total, Path: path, ChangeSetID: changeSetID})
}

// countOf 返回一条写入步骤覆盖的原始条目数；未参与合并的步骤算 1。
func countOf(step plannedStep) int {
	if step.coalescedCount > 0 {
		return step.coalescedCount
	}
	return 1
}
