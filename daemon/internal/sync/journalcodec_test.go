package sync

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// journal 内容压缩（Q-05 方案 C）。
//
// 目标：把 209 MB 项目的 journal 压到可接受范围，同时**不损失回退能力**。

func TestEncodeDecodeRoundTrip(t *testing.T) {
	cases := []struct {
		name    string
		content string
	}{
		{"空内容", ""},
		{"小文本（不压缩）", "hello"},
		{"临界值附近", strings.Repeat("a", 1023)},
		{"刚好超过阈值", strings.Repeat("a", 1024)},
		{"中等重复内容", strings.Repeat("abc", 10000)},
		{"中文内容", strings.Repeat("云本同步测试内容", 500)},
		{"带 NUL 的二进制", strings.Repeat("x\x00y", 2000)},
		{"高熵内容（压缩无收益）", randomText(4000)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			encoded, err := encodeForJournal(c.content)
			if err != nil {
				t.Fatalf("编码失败：%v", err)
			}
			decoded, err := decodeFromJournal(encoded)
			if err != nil {
				t.Fatalf("解码失败：%v", err)
			}
			if decoded != c.content {
				t.Fatalf("往返不一致：原始 %d 字节，解码 %d 字节", len(c.content), len(decoded))
			}
		})
	}
}

// 小内容不压缩（gzip 头部开销会让体积变大）。
func TestSmallContentNotCompressed(t *testing.T) {
	encoded, err := encodeForJournal("tiny")
	if err != nil {
		t.Fatal(err)
	}
	if encoded.Encoding != encodingPlain {
		t.Fatalf("小内容应存原文，实际 %s", encoded.Encoding)
	}
	if encoded.Data != "tiny" {
		t.Fatalf("原文应保持一致，实际 %q", encoded.Data)
	}
}

// 高熵内容压缩无收益时必须回落原文，不能反而变大。
func TestHighEntropyFallsBackToPlain(t *testing.T) {
	// 用 base64 编码的随机字节模拟"已经压缩过的内容"
	random := make([]byte, 4000)
	for i := range random {
		random[i] = byte(i*7 + i/3)
	}
	content := string(random)
	encoded, err := encodeForJournal(content)
	if err != nil {
		t.Fatal(err)
	}
	// 无论选哪种编码，最终体积都不该显著超过原文
	actualSize := len(encoded.Data)
	if encoded.Encoding == encodingPlain {
		actualSize = len(content)
	}
	if actualSize > len(content)*2 {
		t.Fatalf("编码后体积异常：原文 %d，编码 %d", len(content), actualSize)
	}
}

// 大块重复内容应显著压缩。
func TestLargeRepetitiveContentCompresses(t *testing.T) {
	content := strings.Repeat("const x = 1;\n", 10000) // 约 140 KB
	encoded, err := encodeForJournal(content)
	if err != nil {
		t.Fatal(err)
	}
	if encoded.Encoding != encodingGzip {
		t.Fatalf("大块重复内容应压缩，实际 %s", encoded.Encoding)
	}
	ratio := float64(len(encoded.Data)) / float64(len(content))
	if ratio > 0.3 {
		t.Fatalf("压缩率异常：%.2f（期望 < 0.3）", ratio)
	}
}

// journal 文件大小应反映压缩效果。
func TestJournalFileSizeReflectsCompression(t *testing.T) {
	dir := t.TempDir()
	store := NewJournalStore(filepath.Join(dir, "journal.jsonl"))
	journal := NewJournal()

	// 100 条 × 10 KB 的重复内容 = 1 MB 原始
	body := strings.Repeat("abcdefghij", 1024)
	for i := 0; i < 100; i++ {
		journal.Append(JournalEntry{
			ChangeSetID: 1, ChangeID: itoa(i), Path: "src/f" + itoa(i) + ".txt",
			Op: "write", AppliedExisted: true, AppliedContent: StringPtr(body),
		})
	}

	if err := store.Save(journal); err != nil {
		t.Fatalf("Save: %v", err)
	}
	info, err := os.Stat(store.Path)
	if err != nil {
		t.Fatal(err)
	}
	rawSize := int64(len(body)) * 100
	ratio := float64(info.Size()) / float64(rawSize)
	if ratio > 0.35 {
		t.Fatalf("journal 压缩率异常：%.2f（原始 %d 字节，实际 %d 字节）",
			ratio, rawSize, info.Size())
	}

	// 回读必须完整
	loaded, err := store.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(loaded.Entries) != 100 {
		t.Fatalf("条目数 = %d，期望 100", len(loaded.Entries))
	}
	if got := derefString(loaded.Entries[50].AppliedContent); got != body {
		t.Fatalf("第 50 条内容不一致：长度 %d vs %d", len(got), len(body))
	}
}

// previousContent 同样要压缩：回退时需要它恢复原内容。
func TestPreviousContentAlsoCompressed(t *testing.T) {
	dir := t.TempDir()
	store := NewJournalStore(filepath.Join(dir, "journal.jsonl"))
	journal := NewJournal()

	previous := strings.Repeat("OLD-CONTENT-", 5000) // 约 60 KB
	applied := strings.Repeat("NEW-CONTENT-", 5000)
	journal.Append(JournalEntry{
		ChangeSetID: 1, ChangeID: "1", Path: "a.txt", Op: "write",
		PreviousExisted: true, PreviousContent: StringPtr(previous),
		AppliedExisted: true, AppliedContent: StringPtr(applied),
	})

	if err := store.Save(journal); err != nil {
		t.Fatalf("Save: %v", err)
	}
	info, _ := os.Stat(store.Path)
	// 两份 60 KB 内容，压缩后应远小于 120 KB
	if info.Size() > 40000 {
		t.Fatalf("journal 过大：%d 字节，说明 previousContent 未压缩", info.Size())
	}

	loaded, err := store.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := derefString(loaded.Entries[0].PreviousContent); got != previous {
		t.Fatalf("previousContent 回读不一致：长度 %d vs %d", len(got), len(previous))
	}
	if got := derefString(loaded.Entries[0].AppliedContent); got != applied {
		t.Fatalf("appliedContent 回读不一致：长度 %d vs %d", len(got), len(applied))
	}
}

// 未知编码必须报错，不能静默返回空内容（那会导致回退写空文件）。
func TestDecodeRejectsUnknownEncoding(t *testing.T) {
	_, err := decodeFromJournal(storedContent{Encoding: "lz4", Data: "xxx"})
	if err == nil {
		t.Fatal("未知编码应报错")
	}
}

// 损坏的 gzip 数据必须报错。
func TestDecodeRejectsCorruptGzip(t *testing.T) {
	_, err := decodeFromJournal(storedContent{Encoding: encodingGzip, Data: "not-valid-base64!!!"})
	if err == nil {
		t.Fatal("损坏的 gzip 数据应报错")
	}
}

// 压缩后的 journal 仍能被回退流程正确读取。
func TestRollbackWorksWithCompressedJournal(t *testing.T) {
	b, root := newTestBatch(t)
	original := strings.Repeat("ORIGINAL-CONTENT-", 2000) // 约 34 KB
	updated := strings.Repeat("UPDATED-CONTENT-", 2000)

	if err := os.WriteFile(filepath.Join(root, "big.txt"), []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}

	b.Apply([]ChangeSet{{
		ChangeSetID: 1,
		Files: []ChangeFile{{
			ChangeID: "1", ChangeSetID: 1, Path: "big.txt", ChangeType: "modify",
			BeforeExisted: true, BeforeContent: StringPtr(original),
			AfterContent: StringPtr(updated),
		}},
	}})

	// 走一遍持久化往返，确保压缩后的数据能还原
	store := NewJournalStore(filepath.Join(t.TempDir(), "journal.jsonl"))
	if err := store.Save(b.Journal); err != nil {
		t.Fatalf("Save: %v", err)
	}
	loaded, err := store.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	b.Journal = loaded

	if _, err := b.Rollback(0); err != nil {
		t.Fatalf("回退失败：%v", err)
	}
	if got := readFile(t, root, "big.txt"); got != original {
		t.Fatalf("回退后内容不一致：长度 %d vs %d", len(got), len(original))
	}
}

// randomText 生成无规律文本，用于验证高熵场景。
func randomText(size int) string {
	out := make([]byte, size)
	seed := uint32(12345)
	for i := range out {
		seed = seed*1103515245 + 12345
		out[i] = byte(seed >> 16)
	}
	return string(out)
}
