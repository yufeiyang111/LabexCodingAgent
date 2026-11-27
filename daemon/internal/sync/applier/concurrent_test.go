package applier

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// 并发写入必须满足与串行完全相同的结果：内容一致、无残留临时文件。
// 并行只在 S6 才允许上线，但正确性前提必须现在就固定下来，
// 否则到 S6 才发现问题就要重设计 applier。
func TestConcurrentWritesProduceIdenticalResult(t *testing.T) {
	const (
		workers = 8
		files   = 500
		size    = 8 * 1024
	)

	root := t.TempDir()
	a := &Applier{Root: root}

	// 先全部预建目录：并发 MkdirAll 同名目录在 Windows 上会偶发冲突，
	// 生产实现应在批次开始前预建（S2 的 applier 会这么做）。
	for i := 0; i < files; i++ {
		dir := filepath.Join(root, "src", fmt.Sprintf("m%02d", i%7))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
	}

	content := make([][]byte, files)
	for i := range content {
		content[i] = bytes.Repeat([]byte{byte('a' + i%26)}, size)
	}

	jobs := make(chan int, files)
	for i := 0; i < files; i++ {
		jobs <- i
	}
	close(jobs)

	var wg sync.WaitGroup
	errs := make([]error, files)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				rel := filepath.Join("src", fmt.Sprintf("m%02d", i%7), fmt.Sprintf("f%03d.js", i))
				if err := a.Write(rel, content[i]); err != nil {
					errs[i] = err
				}
			}
		}()
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("file %d: %v", i, err)
		}
	}

	for i := 0; i < files; i++ {
		rel := filepath.Join("src", fmt.Sprintf("m%02d", i%7), fmt.Sprintf("f%03d.js", i))
		got, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		if !bytes.Equal(got, content[i]) {
			t.Fatalf("%s: content mismatch (%d vs %d bytes)", rel, len(got), len(content[i]))
		}
	}

	// 残留临时文件会让用户的目录变脏，必须在同步结束后可判定为「已清理」。
	var leftovers []string
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		if ext := filepath.Ext(path); ext == ".tmp" {
			leftovers = append(leftovers, path)
		}
		return nil
	})
	if len(leftovers) > 0 {
		t.Fatalf("temp files left behind: %v", leftovers)
	}
}

// 并发写**同一路径**在 Windows 上会失败：rename 覆盖目标文件时，若另一个
// 句柄正持有该目标，MoveFileEx 返回 ERROR_ACCESS_DENIED。
//
// 这条测试固定的是「失败必须是显式的」：不允许退化成"看起来成功但内容是混合体"。
// 调度层必须保证同一路径只有一个写入者（见 TestPerPathSerialization），
// 而不是靠这里重试——重试会掩盖调度错误，并把写盘时间放大到不可预测。
func TestConcurrentWriteSamePathFailsLoudly(t *testing.T) {
	root := t.TempDir()
	a := &Applier{Root: root}

	first := bytes.Repeat([]byte("A"), 64*1024)
	second := bytes.Repeat([]byte("B"), 64*1024)

	sawError := false
	for round := 0; round < 30; round++ {
		var wg sync.WaitGroup
		var muErr sync.Mutex
		var errs []error
		wg.Add(2)
		for _, body := range [][]byte{first, second} {
			go func(b []byte) {
				defer wg.Done()
				if err := a.Write("same.txt", b); err != nil {
					muErr.Lock()
					errs = append(errs, err)
					muErr.Unlock()
				}
			}(body)
		}
		wg.Wait()

		if len(errs) > 0 {
			sawError = true
		}

		got, err := os.ReadFile(filepath.Join(root, "same.txt"))
		if err != nil {
			continue // 两个都失败时文件可能不存在，同样属于显式失败
		}
		// 无论成功与否，落盘内容必须是某一个完整版本
		if !bytes.Equal(got, first) && !bytes.Equal(got, second) {
			t.Fatalf("round %d: torn write, len=%d", round, len(got))
		}
	}

	if !sawError {
		t.Skip("本平台未出现并发同名覆盖冲突（非 Windows 语义），跳过")
	}
}

// 调度层要求的保证：同一路径串行化后，并发批次的结果与串行完全一致。
func TestPerPathSerialization(t *testing.T) {
	root := t.TempDir()
	a := &Applier{Root: root}

	first := bytes.Repeat([]byte("A"), 32*1024)
	second := bytes.Repeat([]byte("B"), 32*1024)

	for round := 0; round < 50; round++ {
		// 同一路径加锁 → 两次写入串行
		var mu sync.Mutex
		var wg sync.WaitGroup
		wg.Add(2)
		for _, body := range [][]byte{first, second} {
			go func(b []byte) {
				defer wg.Done()
				mu.Lock()
				defer mu.Unlock()
				if err := a.Write("same.txt", b); err != nil {
					t.Errorf("round %d: %v", round, err)
				}
			}(body)
		}
		wg.Wait()

		got, err := os.ReadFile(filepath.Join(root, "same.txt"))
		if err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
		if !bytes.Equal(got, first) && !bytes.Equal(got, second) {
			t.Fatalf("round %d: torn write, len=%d", round, len(got))
		}
	}
}
