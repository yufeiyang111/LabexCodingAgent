// 两处与实现形状有关的优化候选，用于量化「还能不能更快」：
//
//	MkdirAll：每文件调一次，重复检查已存在目录
//	CreateTemp：每次生成随机名并检查冲突
//
// 目录预建是幂等的，不改变任何写入语义；临时文件名需要唯一性但不需要随机性，
// 用「目标名 + 序号」即可，同目录内不会重复。
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	daemonsync "github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/applier"
)

// precreateDirs 在批次开始前把所有父目录建好，返回去重后的目录列表。
func precreateDirs(root string, files []benchFile) error {
	seen := make(map[string]struct{}, 16)
	for _, f := range files {
		dir := filepath.Join(root, filepath.Dir(f.rel))
		if _, ok := seen[dir]; ok {
			continue
		}
		seen[dir] = struct{}{}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return nil
}

// writePrepared 假设父目录已存在，只做 temp → fsync → rename。
func writePrepared(root, relPath string, seq int, content []byte) error {
	target := filepath.Join(root, relPath)
	dir := filepath.Dir(target)
	name := filepath.Join(dir, fmt.Sprintf(".labex-%d.tmp", seq))

	f, err := os.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(content); err != nil {
		f.Close()
		os.Remove(name)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(name)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, target); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}

func runPrepared(root string, files []benchFile) float64 {
	if err := precreateDirs(root, files); err != nil {
		fail(err)
	}
	start := time.Now()
	for i, f := range files {
		if err := writePrepared(root, f.rel, i, f.content); err != nil {
			fail(err)
		}
	}
	return float64(time.Since(start).Microseconds()) / 1000
}

// variantBench 对比「逐文件 MkdirAll + CreateTemp」与「预建目录 + 定名临时文件」。
func variantBench(root string, files []benchFile, rounds int) {
	fmt.Printf("=== 6. 写入路径变体（交替 %d 轮，中位数）===\n", rounds)
	fmt.Println("变体\t中位(ms)\tmin\tp90\t每文件(ms)\t相对基线")

	type variant struct {
		name string
		fn   func(dir string) float64
	}
	variants := []variant{
		{"基线 Applier.Write", func(dir string) float64 {
			return runApplierWith(&daemonsync.Applier{Root: dir}, files)
		}},
		{"预建目录 + 定名临时文件", func(dir string) float64 { return runPrepared(dir, files) }},
	}

	samples := make([][]float64, len(variants))
	for i := range samples {
		samples[i] = make([]float64, 0, rounds)
	}
	for r := 0; r < rounds; r++ {
		for i, v := range variants {
			dir, err := os.MkdirTemp(root, "var-")
			if err != nil {
				fail(err)
			}
			samples[i] = append(samples[i], v.fn(dir))
			os.RemoveAll(dir)
		}
	}

	base := median(samples[0])
	for i, v := range variants {
		s := append([]float64(nil), samples[i]...)
		sort.Float64s(s)
		med := median(samples[i])
		fmt.Printf("%s\t%.1f\t%.1f\t%.1f\t%.1f\t%.2fx\n",
			v.name, med, s[0], p90(s), med/float64(len(files)), med/base)
	}
	fmt.Println()
}
