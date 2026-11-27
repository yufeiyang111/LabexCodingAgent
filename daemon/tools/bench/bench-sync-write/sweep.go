package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

type benchFile struct {
	rel     string
	content []byte
}

func makeFiles(count, size int) []benchFile {
	files := make([]benchFile, count)
	for i := range files {
		files[i].rel = filepath.Join("src", fmt.Sprintf("mod%02d", i%7), fmt.Sprintf("f%03d.js", i))
		files[i].content = bytesOf(size, i)
	}
	return files
}

func bytesOf(size, seed int) []byte {
	b := make([]byte, size)
	for i := range b {
		b[i] = byte('a' + (seed+i)%26)
	}
	return b
}

func runFresh(root string, files []benchFile) float64 {
	dir, err := os.MkdirTemp(root, "sweep-")
	if err != nil {
		fail(err)
	}
	defer os.RemoveAll(dir)
	start := time.Now()
	for _, f := range files {
		if err := writeVariant(dir, f.rel, f.content, true); err != nil {
			fail(err)
		}
	}
	return float64(time.Since(start).Microseconds()) / 1000
}

// attribution 用交替采样量化「原子性 + 持久性」的代价。
//
// 变体必须紧邻交替执行：单独测量某个变体时，机器负载漂移（本机常驻浏览器进程
// 会周期性抢 CPU）足以淹没差异——首版测出「无 fsync 反而慢 20%」就是这个假象。
func attribution(root string, files []benchFile, rounds int) {
	fmt.Printf("=== 2. 归因变体（交替采样 %d 轮，中位数）===\n", rounds)
	fmt.Println("变体\t中位(ms)\tmin\tp90\t相对原子写")

	type variant struct {
		name string
		fn   func(dir string) float64
	}
	variants := []variant{
		{"原子写 含 fsync", func(dir string) float64 { return runVariant(dir, files, true) }},
		{"原子写 无 fsync", func(dir string) float64 { return runVariant(dir, files, false) }},
		{"直接覆写 无临时文件", func(dir string) float64 { return directWrite(dir, files) }},
	}

	samples := make([][]float64, len(variants))
	for i := range samples {
		samples[i] = make([]float64, 0, rounds)
	}
	for round := 0; round < rounds; round++ {
		for i, v := range variants {
			dir, err := os.MkdirTemp(root, "attr-")
			if err != nil {
				fail(err)
			}
			samples[i] = append(samples[i], v.fn(dir))
			os.RemoveAll(dir)
		}
	}

	base := median(samples[0])
	for i, v := range variants {
		sorted := append([]float64(nil), samples[i]...)
		sort.Float64s(sorted)
		fmt.Printf("%s\t%.1f\t%.1f\t%.1f\t%.2fx\n",
			v.name, median(samples[i]), sorted[0], p90(sorted), median(samples[i])/base)
	}
	fmt.Println()
}

func runVariant(dir string, files []benchFile, doSync bool) float64 {
	start := time.Now()
	for _, f := range files {
		if err := writeVariant(dir, f.rel, f.content, doSync); err != nil {
			fail(err)
		}
	}
	return float64(time.Since(start).Microseconds()) / 1000
}

// writeVariant 与 Applier.Write 的步骤逐条对应，唯一差别是 fsync 可选。
// 归因测量必须与生产实现保持同一形状，否则量到的是别的代码路径。
func writeVariant(root, relPath string, content []byte, doSync bool) error {
	target := filepath.Join(root, relPath)
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".labex-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(content); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if doSync {
		if err := tmp.Sync(); err != nil {
			tmp.Close()
			os.Remove(name)
			return err
		}
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, target); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}

func directWrite(dir string, files []benchFile) float64 {
	start := time.Now()
	for _, f := range files {
		target := filepath.Join(dir, f.rel)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			fail(err)
		}
		if err := os.WriteFile(target, f.content, 0o644); err != nil {
			fail(err)
		}
	}
	return float64(time.Since(start).Microseconds()) / 1000
}

// phaseProfile 把单文件写入拆成系统调用，定位真正的成本项。
func phaseProfile(root string, files []benchFile) {
	fmt.Println("=== 3. 单项系统调用成本（73 文件累计，3 轮中位数）===")
	samples := make([]map[string]float64, 0, 3)
	for i := 0; i < 3; i++ {
		dir := filepath.Join(root, fmt.Sprintf("phases-%d", i))
		samples = append(samples, profileOnce(dir, files))
		os.RemoveAll(dir)
	}
	stages := []string{"mkdir", "createtemp", "write", "chmod", "fsync", "close", "rename"}
	fmt.Println("阶段\t累计(ms)\t每次(µs)")
	var total float64
	for _, stage := range stages {
		values := make([]float64, len(samples))
		for i, s := range samples {
			values[i] = s[stage]
		}
		med := median(values)
		total += med
		fmt.Printf("%s\t%.1f\t%.0f\n", stage, med, med*1000/fileCount)
	}
	fmt.Printf("合计\t%.1f\t%.0f\n\n", total, total*1000/fileCount)
}

func profileOnce(dir string, files []benchFile) map[string]float64 {
	acc := map[string]float64{}
	add := func(name string, since time.Time) {
		acc[name] += float64(time.Since(since).Microseconds()) / 1000
	}
	for _, f := range files {
		target := filepath.Join(dir, f.rel)

		t := time.Now()
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			fail(err)
		}
		add("mkdir", t)

		t = time.Now()
		tmp, err := os.CreateTemp(filepath.Dir(target), ".labex-*.tmp")
		if err != nil {
			fail(err)
		}
		add("createtemp", t)
		name := tmp.Name()

		t = time.Now()
		if _, err := tmp.Write(f.content); err != nil {
			fail(err)
		}
		add("write", t)

		t = time.Now()
		if err := tmp.Chmod(0o644); err != nil {
			fail(err)
		}
		add("chmod", t)

		t = time.Now()
		if err := tmp.Sync(); err != nil {
			fail(err)
		}
		add("fsync", t)

		t = time.Now()
		if err := tmp.Close(); err != nil {
			fail(err)
		}
		add("close", t)

		t = time.Now()
		if err := os.Rename(name, target); err != nil {
			fail(err)
		}
		add("rename", t)
	}
	return acc
}

// sizeSweep 判断成本是「按文件个数」还是「按字节数」。
// 结论决定优化方向：前者要减少文件数，后者要减少带宽。
func sizeSweep(root string) {
	fmt.Println("=== 4. 文件大小扫描（每组 73 文件，3 轮中位数，全新目录）===")
	fmt.Println("单文件\t总字节\t耗时(ms)\t每文件(ms)\tMB/s")
	for _, c := range []struct {
		label string
		size  int
	}{
		{"4 KiB", 4 * 1024},
		{"32 KiB", 32 * 1024},
		{"137 KiB", 137 * 1024},
		{"512 KiB", 512 * 1024},
	} {
		files := makeFiles(fileCount, c.size)
		med := median(collect(3, func() float64 { return runFresh(root, files) }))
		total := float64(fileCount * c.size)
		fmt.Printf("%s\t%.2f MiB\t%.1f\t%.1f\t%.1f\n",
			c.label, total/1024/1024, med, med/fileCount, total/1024/1024/(med/1000))
	}
	fmt.Println()
}

// scaleSweep 用真实项目规模压测：本仓库剔除依赖后是 1,976 文件 / 209 MB。
// 73 文件的数据集只能证明「固定开销可接受」，证明不了「真实仓库能同步」。
func scaleSweep(root string) {
	fmt.Println("=== 5. 规模扫描（真实项目量级，3 轮中位数）===")
	fmt.Println("场景\t文件数\t总量\t耗时(ms)\t每文件(ms)\tMB/s")
	cases := []struct {
		label string
		count int
		size  int
	}{
		{"项目 277（剔除依赖）", 234, 74 * 1024 * 1024 / 234},
		{"本仓库（剔除依赖）", 1976, 209 * 1024 * 1024 / 1976},
		{"10 MiB 摊到 1,460 小文件", 1460, 7 * 1024},
	}
	for _, c := range cases {
		files := makeFiles(c.count, c.size)
		med := median(collect(3, func() float64 { return runFresh(root, files) }))
		total := float64(c.count * c.size)
		fmt.Printf("%s\t%d\t%.1f MiB\t%.1f\t%.1f\t%.1f\n",
			c.label, c.count, total/1024/1024, med, med/float64(c.count),
			total/1024/1024/(med/1000))
	}
	fmt.Println()
}

func collect(n int, fn func() float64) []float64 {
	out := make([]float64, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, fn())
	}
	return out
}
