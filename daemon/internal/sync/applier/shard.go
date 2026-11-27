// shard.go 按路径分片并行执行写入步骤。
//
// 分片键必须是路径而不是下标：按下标分片时同一路径在两次投递中可能落到
// 不同 shard，并发执行就会撞上 Windows 的 ERROR_ACCESS_DENIED
// （rename 覆盖的目标正被另一句柄持有）。按路径哈希分片保证同一路径
// 永远在同一 shard，串行性由调度结构保证，不依赖运行时锁。
package applier

import (
	"crypto/sha256"
	"sync"
)

// applySharded 并行执行步骤，返回失败的步骤。
//
// 每一步写成功后向 progress 记一笔；回退路径传 nil，不产生进度。
func (b *BatchApplier) applySharded(steps []plannedStep, limits Limits, progress *progressCounter) []ApplyFailure {
	shardCount := limits.Shards
	if shardCount > len(steps) {
		shardCount = len(steps)
	}
	if shardCount <= 1 {
		return b.applySerial(steps, progress)
	}

	shards := make([][]plannedStep, shardCount)
	for _, step := range steps {
		index := shardIndex(step.path, shardCount)
		shards[index] = append(shards[index], step)
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	var failures []ApplyFailure
	for _, shard := range shards {
		if len(shard) == 0 {
			continue
		}
		wg.Add(1)
		go func(items []plannedStep) {
			defer wg.Done()
			for _, step := range items {
				if err := b.applyOne(step); err != nil {
					mu.Lock()
					failures = append(failures, ApplyFailure{Path: step.path, Err: err})
					mu.Unlock()
					continue
				}
				progress.add(step.path, step.changeSetID, countOf(step))
			}
		}(shard)
	}
	wg.Wait()
	return failures
}

func (b *BatchApplier) applySerial(steps []plannedStep, progress *progressCounter) []ApplyFailure {
	var failures []ApplyFailure
	for _, step := range steps {
		if err := b.applyOne(step); err != nil {
			failures = append(failures, ApplyFailure{Path: step.path, Err: err})
			continue
		}
		progress.add(step.path, step.changeSetID, countOf(step))
	}
	return failures
}

// applyOne 执行单个步骤。
func (b *BatchApplier) applyOne(step plannedStep) error {
	if step.op == "delete" {
		return b.Applier.Delete(step.path)
	}
	return b.Applier.Write(step.path, step.content)
}

// shardIndex 用路径的哈希决定分片，保证同一路径恒定落同一片。
//
// 为什么用 SHA-256 而不是更便宜的哈希：S2 实测比较过四种策略
// （路径 SHA-256 / 目录哈希 / 顶层目录 / 首字符），路径 SHA-256 最快——
// 它把文件均匀打散到全部分片，而"保留目录局部性"的几种策略都退化成
// 1–4 片，并行度直接损失。哈希本身的开销在 73 文件上不到 0.1 ms。
func shardIndex(path string, shardCount int) int {
	if shardCount <= 1 {
		return 0
	}
	sum := sha256.Sum256([]byte(path))
	var value uint64
	for i := 0; i < 8; i++ {
		value = value<<8 | uint64(sum[i])
	}
	return int(value % uint64(shardCount))
}
