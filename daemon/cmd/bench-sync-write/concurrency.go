// 并发写盘：close() 单项就占 61% 且是延迟而非 CPU，说明写入在等 OS。
// 若属实，多文件并发可以把等待重叠起来——这与浏览器端「提交本身串行、
// 并发无效」的结论相反，必须实测而不是照搬。
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// writeOne 是 writePrepared 的并发安全版本：临时文件名带 worker id，
// 避免同一目录下两个 worker 撞名（预建目录后同目录文件会并行）。
func writeOne(root, relPath string, worker, seq int, content []byte) error {
	target := filepath.Join(root, relPath)
	dir := filepath.Dir(target)
	name := filepath.Join(dir, fmt.Sprintf(".labex-w%d-%d.tmp", worker, seq))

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

func runParallel(root string, files []benchFile, workers int) float64 {
	if err := precreateDirs(root, files); err != nil {
		fail(err)
	}
	if workers <= 1 {
		start := time.Now()
		for i, f := range files {
			if err := writeOne(root, f.rel, 0, i, f.content); err != nil {
				fail(err)
			}
		}
		return float64(time.Since(start).Microseconds()) / 1000
	}

	jobs := make(chan int, len(files))
	for i := range files {
		jobs <- i
	}
	close(jobs)

	var wg sync.WaitGroup
	var firstErr error
	var mu sync.Mutex
	start := time.Now()
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for idx := range jobs {
				if err := writeOne(root, files[idx].rel, worker, idx, files[idx].content); err != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = err
					}
					mu.Unlock()
					return
				}
			}
		}(w)
	}
	wg.Wait()
	elapsed := float64(time.Since(start).Microseconds()) / 1000
	if firstErr != nil {
		fail(firstErr)
	}
	return elapsed
}

// concurrencyBench 扫并发度。目录结构是 7 个目录 × N 文件，
// 同目录内并行写会受到 NTFS 目录锁影响，因此结果也反映目录布局。
func concurrencyBench(root string, files []benchFile, workers []int, rounds int) {
	fmt.Printf("\n=== 7. 并发写盘（%d 文件 × %d B，交替 %d 轮，中位数）===\n",
		len(files), len(files[0].content), rounds)
	fmt.Println("并发度\t中位(ms)\tmin\t每文件(ms)\t相对串行")

	samples := make(map[int][]float64, len(workers))
	for r := 0; r < rounds; r++ {
		for _, w := range workers {
			dir, err := os.MkdirTemp(root, "par-")
			if err != nil {
				fail(err)
			}
			samples[w] = append(samples[w], runParallel(dir, files, w))
			os.RemoveAll(dir)
		}
	}

	base := median(samples[1])
	for _, w := range workers {
		s := append([]float64(nil), samples[w]...)
		sort.Float64s(s)
		fmt.Printf("%d\t%.1f\t%.1f\t%.1f\t%.2fx\n",
			w, median(samples[w]), s[0], median(samples[w])/float64(len(files)), median(samples[w])/base)
	}
}
