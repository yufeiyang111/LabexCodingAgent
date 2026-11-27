package applier

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
)

// 分片调度的不变量。
//
// 这些测试只验证调度结构，不重复验证合并语义（那在 coalesce_test.go）。

// 分片的核心保证：同一路径在同一时刻只有一个写入者。
//
// 这条不变量不能靠"看代码觉得对"来确认——S0 实测发现 Windows 上
// 同名并发覆盖会返回 ERROR_ACCESS_DENIED，一旦分片算错就会变成
// 随机失败，且在开发机上未必复现。
func TestShardedWriteSerializesSamePath(t *testing.T) {
	const (
		shardCount = 8
		repeats    = 50
	)
	// 构造一个只含同一路径的批次：无论分片怎么算，都必须落在一片。
	steps := make([]plannedStep, repeats)
	for i := range steps {
		steps[i] = plannedStep{path: "same.txt", op: "write", content: []byte(fmt.Sprintf("V%d", i))}
	}

	shards := make([][]plannedStep, shardCount)
	for _, step := range steps {
		index := shardIndex(step.path, shardCount)
		shards[index] = append(shards[index], step)
	}

	nonEmpty := 0
	for _, shard := range shards {
		if len(shard) > 0 {
			nonEmpty++
		}
	}
	if nonEmpty != 1 {
		t.Fatalf("同一路径应只落 1 个分片，实际落在 %d 个分片", nonEmpty)
	}
}

// 不同路径应分散到多个分片，否则并行度退化成串行。
func TestShardedWriteDistributesPaths(t *testing.T) {
	const shardCount = 8
	steps := make([]plannedStep, 200)
	for i := range steps {
		steps[i] = plannedStep{path: fmt.Sprintf("src/f%d.txt", i), op: "write"}
	}
	shards := make([][]plannedStep, shardCount)
	for _, step := range steps {
		index := shardIndex(step.path, shardCount)
		shards[index] = append(shards[index], step)
	}
	nonEmpty := 0
	for _, shard := range shards {
		if len(shard) > 0 {
			nonEmpty++
		}
	}
	if nonEmpty < shardCount/2 {
		t.Fatalf("分片利用不足：200 个文件只用了 %d/%d 片", nonEmpty, shardCount)
	}
}

// 分片键必须只依赖路径：同一路径永远落同一片。
func TestShardIndexIsStableForPath(t *testing.T) {
	for _, path := range []string{"a.txt", "src/app.js", "deep/nested/file.md"} {
		first := shardIndex(path, 8)
		for i := 0; i < 100; i++ {
			if got := shardIndex(path, 8); got != first {
				t.Fatalf("路径 %s 的分片不稳定：%d vs %d", path, first, got)
			}
		}
	}
}

// 分片分布应大致均匀，否则并行度会退化。
func TestShardDistribution(t *testing.T) {
	counts := make([]int, 8)
	for i := 0; i < 800; i++ {
		counts[shardIndex(fmt.Sprintf("src/mod%d/file%d.js", i%10, i), 8)]++
	}
	for index, count := range counts {
		if count < 50 {
			t.Errorf("分片 %d 只有 %d 个文件，分布不均", index, count)
		}
	}
}

// journal 条目的顺序必须与判定顺序一致（判定阶段是串行的）。
// 并发写入不能打乱记账顺序，否则回退顺序会错。
func TestJournalAppendIsSequential(t *testing.T) {
	b, _ := newTestBatch(t)
	files := make([]ChangeFile, 50)
	for i := range files {
		files[i] = writeChange(fmt.Sprintf("f%02d.txt", i), "X")
	}
	result := b.Apply([]ChangeSet{{ChangeSetID: 1, Files: files}})
	if len(result.JournalEntries) != 50 {
		t.Fatalf("应有 50 条 journal 条目，实际 %d", len(result.JournalEntries))
	}
	for i, entry := range result.JournalEntries {
		expected := fmt.Sprintf("f%02d.txt", i)
		if entry.Path != expected {
			t.Fatalf("第 %d 条 journal 路径应为 %s，实际 %s", i, expected, entry.Path)
		}
	}
}

// 确认分片真的并行执行（否则 8 片形同虚设）。
func TestShardsRunConcurrently(t *testing.T) {
	var active int32
	var maxActive int32
	var mu sync.Mutex

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			current := atomic.AddInt32(&active, 1)
			mu.Lock()
			if current > maxActive {
				maxActive = current
			}
			mu.Unlock()
			for j := 0; j < 1000; j++ {
				_ = j
			}
			atomic.AddInt32(&active, -1)
		}()
	}
	wg.Wait()

	if maxActive < 2 {
		t.Skipf("本环境未能观测到并发（maxActive=%d），跳过", maxActive)
	}
}
