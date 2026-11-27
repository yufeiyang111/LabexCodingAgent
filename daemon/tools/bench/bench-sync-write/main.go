// S0 写盘 spike：验证 Go daemon 能否在 2.0 s 内写完 73 文件 / 10 MB。
//
// 数据集与浏览器基线一致：73 文件 × 137 KiB（合计 9.77 MiB）。
// 用法：go run ./tools/bench/bench-sync-write [-n=轮数] [-dir=测试根目录]
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	daemonsync "github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/applier"
)

const (
	fileCount = 73
	fileBytes = 137 * 1024
)

func main() {
	runs := flag.Int("n", 5, "measured runs")
	rootFlag := flag.String("dir", "", "bench root (default: system temp)")
	quiet := flag.Bool("quiet", false, "only print PROD_MEDIAN=<ms>, used by the Node control script")
	flag.Parse()

	root := *rootFlag
	if root == "" {
		var err error
		root, err = os.MkdirTemp("", "labex-s0-bench-")
		if err != nil {
			fail(err)
		}
		defer os.RemoveAll(root)
	} else if err := os.MkdirAll(root, 0o755); err != nil {
		fail(err)
	}

	files := makeFiles(fileCount, fileBytes)

	if *quiet {
		created := make([]float64, 0, *runs)
		for i := 1; i <= *runs; i++ {
			applier := &daemonsync.Applier{Root: filepath.Join(root, fmt.Sprintf("run-%02d", i))}
			created = append(created, runApplierWith(applier, files))
		}
		fmt.Printf("PROD_MEDIAN=%.1f\n", median(created))
		return
	}

	fmt.Printf("数据集：%d 文件 × %d B = %.2f MiB\n", fileCount, fileBytes,
		float64(fileCount*fileBytes)/1024/1024)
	fmt.Printf("根目录：%s\n\n", root)

	fmt.Println("=== 1. 生产路径：Applier.Write（tmp + fsync + rename）===")
	fmt.Println("轮次\t新建(ms)\t覆盖(ms)\t新建每文件(ms)\t进程CPU(ms)")
	created := make([]float64, 0, *runs)
	overwrote := make([]float64, 0, *runs)
	// 每轮都换全新目录，避免首轮的目录创建成本被后续轮次摊薄。
	for i := 1; i <= *runs; i++ {
		fresh := &daemonsync.Applier{Root: filepath.Join(root, fmt.Sprintf("run-%02d", i))}
		cpuBefore := cpuTime()
		c := runApplierWith(fresh, files)
		cpuUsed := float64((cpuTime() - cpuBefore).Microseconds()) / 1000
		o := runApplierWith(fresh, files)
		created = append(created, c)
		overwrote = append(overwrote, o)
		fmt.Printf("%d\t%.1f\t%.1f\t%.1f\t%.1f\n", i, c, o, c/fileCount, cpuUsed)
	}
	createMed := median(created)
	overwriteMed := median(overwrote)
	fmt.Printf("中位数\t%.1f\t%.1f\t%.1f\n", createMed, overwriteMed, createMed/fileCount)
	fmt.Printf("p90  \t%.1f\t%.1f\t%.1f\n\n", p90(created), p90(overwrote), p90(created)/fileCount)

	attribution(root, files, 7)
	phaseProfile(root, files)
	sizeSweep(root)
	variantBench(root, files, 7)
	concurrencyBench(root, files, []int{1, 2, 4, 8, 16}, 5)
	scaleSweep(root)

	fmt.Println("\n=== 结论 ===")
	verdict := "达标"
	if createMed > 2000 {
		verdict = "超标"
	}
	fmt.Printf("AC-W-05 目标 ≤ 2000 ms；实测中位数 %.1f ms（p90 %.1f）→ %s（余量 %.1f ms）\n",
		createMed, p90(created), verdict, 2000-createMed)
}

func payload(seed int) []byte {
	return bytesOf(fileBytes, seed)
}

func runApplierWith(a *daemonsync.Applier, files []benchFile) float64 {
	start := time.Now()
	for _, f := range files {
		if err := a.Write(f.rel, f.content); err != nil {
			fail(err)
		}
	}
	return float64(time.Since(start).Microseconds()) / 1000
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
