// journal 压缩效果实测：用真实项目文件验证 Q-05 方案 C 是否真的可行。
//
// 用真实文件而不是合成数据：压缩率强烈依赖内容特征（源码 vs 二进制、
// 重复度、是否已压缩）。合成数据算出的比例没有参考价值。
package main

import (
	"compress/gzip"
	"encoding/base64"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type sample struct {
	path string
	size int64
	body []byte
}

func main() {
	root := flag.String("dir", "", "要测量的项目目录")
	limit := flag.Int("files", 300, "最多取多少个文件")
	flag.Parse()

	if *root == "" {
		fmt.Println("用法：bench-journal-codec -dir=<项目目录> [-files=300]")
		os.Exit(2)
	}

	samples, err := collect(*root, *limit)
	if err != nil {
		fmt.Fprintf(os.Stderr, "收集失败：%v\n", err)
		os.Exit(1)
	}
	if len(samples) == 0 {
		fmt.Fprintln(os.Stderr, "没有可测量的文件")
		os.Exit(1)
	}

	var rawTotal, gzipTotal, base64Total int64
	for _, s := range samples {
		rawTotal += s.size
		compressed, err := gzipBytes(s.body)
		if err != nil {
			continue
		}
		// journal 里存的是 base64(gzip)，所以实际体积要算 base64 之后
		encoded := int64(len(base64.StdEncoding.EncodeToString(compressed)))
		if encoded < s.size {
			gzipTotal += encoded
			base64Total += encoded
		} else {
			gzipTotal += s.size
			base64Total += s.size
		}
	}

	fmt.Printf("样本：%d 个文件\n", len(samples))
	fmt.Printf("原始总量：%.2f MiB\n", float64(rawTotal)/1024/1024)
	fmt.Printf("压缩后：%.2f MiB\n", float64(base64Total)/1024/1024)
	fmt.Printf("压缩率：%.1f%%\n", float64(base64Total)/float64(rawTotal)*100)

	// 按文件类型统计，找出压缩效果差的类型
	byExt := make(map[string][2]int64)
	for _, s := range samples {
		ext := strings.ToLower(filepath.Ext(s.path))
		if ext == "" {
			ext = "(无扩展名)"
		}
		compressed, err := gzipBytes(s.body)
		if err != nil {
			continue
		}
		encoded := int64(len(base64.StdEncoding.EncodeToString(compressed)))
		if encoded >= s.size {
			encoded = s.size
		}
		stat := byExt[ext]
		byExt[ext] = [2]int64{stat[0] + s.size, stat[1] + encoded}
	}

	type row struct {
		ext         string
		raw, packed int64
	}
	rows := make([]row, 0, len(byExt))
	for ext, stat := range byExt {
		rows = append(rows, row{ext, stat[0], stat[1]})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].raw > rows[j].raw })

	fmt.Println("\n按扩展名（按原始体积降序，前 12）：")
	fmt.Println("扩展名\t原始\t压缩后\t压缩率")
	for index, r := range rows {
		if index >= 12 {
			break
		}
		ratio := 100.0
		if r.raw > 0 {
			ratio = float64(r.packed) / float64(r.raw) * 100
		}
		fmt.Printf("%s\t%.1f KiB\t%.1f KiB\t%.0f%%\n",
			r.ext, float64(r.raw)/1024, float64(r.packed)/1024, ratio)
	}

	// 推算 209 MB 项目
	fmt.Println("\n=== 推算 ===")
	ratio := float64(base64Total) / float64(rawTotal)
	for _, sizeMB := range []float64{10, 74, 209} {
		rawBytes := sizeMB * 1024 * 1024
		packed := rawBytes * ratio
		verdict := "OK"
		if packed > 128*1024*1024 {
			verdict = "超 128 MiB 上限"
		}
		fmt.Printf("%.0f MB 项目 → journal 约 %.1f MiB（%s）\n", sizeMB, packed/1024/1024, verdict)
	}
}

func collect(root string, limit int) ([]sample, error) {
	skip := map[string]bool{
		"node_modules": true, ".git": true, "target": true, "dist": true,
		"build": true, "out": true, "coverage": true, ".idea": true,
		".vscode": true, "__pycache__": true, "venv": true, ".venv": true,
	}
	var out []sample
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			if skip[info.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if len(out) >= limit {
			return filepath.SkipAll
		}
		// 只取文本类文件：这些才是 journal 会存的内容
		if !isTextLike(path) {
			return nil
		}
		if info.Size() > 2*1024*1024 {
			return nil
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		// 含 NUL 的按二进制跳过（daemon 本身也不写这类文件）
		if strings.ContainsRune(string(body), 0) {
			return nil
		}
		out = append(out, sample{path: path, size: info.Size(), body: body})
		return nil
	})
	return out, err
}

func isTextLike(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".js", ".mjs", ".ts", ".tsx", ".jsx", ".vue", ".java", ".go", ".py",
		".css", ".scss", ".html", ".json", ".md", ".txt", ".yml", ".yaml",
		".xml", ".sql", ".sh", ".bat", ".properties", ".gradle", ".toml":
		return true
	}
	return false
}

func gzipBytes(body []byte) ([]byte, error) {
	var buffer strings.Builder
	writer, err := gzip.NewWriterLevel(&buffer, gzip.BestSpeed)
	if err != nil {
		return nil, err
	}
	if _, err := writer.Write(body); err != nil {
		writer.Close()
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return []byte(buffer.String()), nil
}

var _ = io.Discard
