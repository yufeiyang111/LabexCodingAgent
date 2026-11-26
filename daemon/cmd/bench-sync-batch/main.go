// S2 基准：用**真实** BatchApplier 跑 S0 的数据集，验证分片调度
// 是否把 S0 的串行 1,344 ms 压到预期的约 380 ms。
//
// 与 S0 的区别：S0 测的是裸 Applier.Write 循环；这里测的是完整批次路径，
// 含判定、合并、分片、journal 记录。判定与 journal 的成本必须一起看，
// 否则会得到一个"只在基准代码里成立"的数字。
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	daemonsync "github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync"
)

const (
	fileCount = 73
	fileBytes = 137 * 1024
)

func main() {
	runs := flag.Int("n", 5, "measured runs")
	flag.Parse()

	root, err := os.MkdirTemp("", "labex-s2-bench-")
	if err != nil {
		fail(err)
	}
	defer os.RemoveAll(root)

	files := make([]daemonsync.ChangeFile, fileCount)
	for i := range files {
		files[i] = daemonsync.ChangeFile{
			ChangeID:      fmt.Sprintf("c%03d", i),
			ChangeSetID:   1,
			Path:          filepath.Join("src", fmt.Sprintf("mod%02d", i%7), fmt.Sprintf("f%03d.js", i)),
			ChangeType:    "create",
			BeforeExisted: false,
			AfterContent:  stringPtr(payload(i)),
		}
	}

	fmt.Printf("数据集：%d 文件 × %d B = %.2f MiB\n", fileCount, fileBytes,
		float64(fileCount*fileBytes)/1024/1024)
	fmt.Printf("（对比 S0 串行 1,344 ms / 8 路 380 ms）\n\n")

	fmt.Println("分片数\t中位(ms)\tmin\tp90\t每文件(ms)\t相对串行")
	shardOptions := []int{1, 2, 4, 8, 16}
	results := make(map[int][]float64)

	for round := 0; round < *runs; round++ {
		for _, shards := range shardOptions {
			dir := filepath.Join(root, fmt.Sprintf("s%d-r%d", shards, round))
			limits := daemonsync.DefaultLimits()
			limits.Shards = shards
			applier := &daemonsync.BatchApplier{
				Applier: &daemonsync.Applier{Root: dir},
				Journal: daemonsync.NewJournal(),
				Limits:  limits,
				Policy:  daemonsync.PolicyStrict,
			}
			start := time.Now()
			result := applier.Apply([]daemonsync.ChangeSet{{ChangeSetID: 1, Files: files}})
			elapsed := float64(time.Since(start).Microseconds()) / 1000
			if len(result.Failures) > 0 {
				fail(fmt.Errorf("shards=%d: %v", shards, result.Failures[0].Err))
			}
			results[shards] = append(results[shards], elapsed)
			os.RemoveAll(dir)
		}
	}

	base := median(results[1])
	for _, shards := range shardOptions {
		sorted := append([]float64(nil), results[shards]...)
		sort.Float64s(sorted)
		med := median(results[shards])
		fmt.Printf("%d\t%.1f\t%.1f\t%.1f\t%.1f\t%.2fx\n",
			shards, med, sorted[0], p90(sorted), med/fileCount, med/base)
	}

	fmt.Println("\n=== journal 写入成本 ===")
	dir := filepath.Join(root, "journal-cost")
	journalPath := filepath.Join(dir, "journal.jsonl")
	store := daemonsync.NewJournalStore(journalPath)
	journal := daemonsync.NewJournal()
	limits := daemonsync.DefaultLimits()
	applier := &daemonsync.BatchApplier{
		Applier: &daemonsync.Applier{Root: filepath.Join(dir, "work")},
		Journal: journal,
		Limits:  limits,
		Policy:  daemonsync.PolicyStrict,
	}
	result := applier.Apply([]daemonsync.ChangeSet{{ChangeSetID: 1, Files: files}})

	start := time.Now()
	if err := store.Save(journal); err != nil {
		fail(err)
	}
	saveElapsed := float64(time.Since(start).Microseconds()) / 1000

	info, _ := os.Stat(journalPath)
	fmt.Printf("journal 条目数\t%d\n", len(result.JournalEntries))
	fmt.Printf("journal 文件大小\t%.1f KiB\n", float64(info.Size())/1024)
	fmt.Printf("一次 Save 耗时\t%.1f ms\n", saveElapsed)
	fmt.Printf("占整批比例\t%.1f%%\n", saveElapsed/median(results[8])*100)

	fmt.Println("\n=== 结论 ===")
	best := median(results[8])
	fmt.Printf("默认 8 分片：%.1f ms（S0 串行基线 1,344 ms，提升 %.2fx）\n",
		best, 1344/best)
	if best > 380*1.5 {
		fmt.Println("注意：明显慢于 S0 的裸并发数据（380 ms），差值来自判定 + 合并 + journal 记账。")
	}
}

func payload(seed int) string {
	b := make([]byte, fileBytes)
	for i := range b {
		b[i] = byte('a' + (seed+i)%26)
	}
	return string(b)
}

func stringPtr(value string) *string {
	return &value
}

func median(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	mid := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[mid]
	}
	return (sorted[mid-1] + sorted[mid]) / 2
}

func p90(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	return sorted[int(float64(len(sorted)-1)*0.9)]
}

func fail(err error) {
	fmt.Fprintf(os.Stderr, "bench failed: %v\n", err)
	os.Exit(1)
}
