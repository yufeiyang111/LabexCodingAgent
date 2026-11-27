// journalcodec.go 决定 journal 里 appliedContent / previousContent 的存储形态。
//
// 背景（S2 报告 §7）：journal 每条记录保存文件完整内容，体积等于项目大小。
// 实测 73 文件 / 10 MB → 10 MB journal；真实仓库 209 MB → 209 MB journal。
// 浏览器版有 32 MiB 上限，超出直接失败——大项目首次同步会因 journal 超限而中断。
//
// 三种可选形态（对应 design Q-05）：
//
//	A 存原文       回退可完整恢复  体积 = 项目大小
//	B 只存哈希     无法恢复原内容  体积 = 64 B/条
//	C 存压缩原文   回退可完整恢复  体积 ≈ 21%（实测 gzip 比）
//
// 本实现选 C。理由：
//   - 「撤销同步」是这个功能对用户的核心承诺之一，B 会直接取消它
//     （只剩"删掉同步进来的文件"，恢复不了同步前的内容）
//   - gzip 实测 152.4 MB → 31.3 MB，压缩率 21%，把 209 MB 压到约 44 MB
//   - 代价只有回退时一次解压，且解压只发生在用户显式要求回退时
//
// 编码标记是必须的：读取时必须知道该不该解压。用独立字段而不是内容前缀，
// 否则"内容恰好以某个标记开头"会变成一类新的边界情况。
package journal

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
)

// journalEncoding 标记内容字段的编码方式。
type journalEncoding string

const (
	encodingPlain journalEncoding = "plain"
	encodingGzip  journalEncoding = "gzip"
)

// gzipThreshold 小于此字节数的内容不压缩。
//
// gzip 有约 20 字节的头部开销；对几百字节的内容压缩后往往更大。
// 小文件本来也不占空间，跳过压缩能省一次无意义的 CPU。
const gzipThreshold = 1024

// storedContent 是内容字段的磁盘表示。
type storedContent struct {
	Encoding journalEncoding `json:"encoding"`
	// Data 在 plain 时是原文，在 gzip 时是 base64 编码的压缩字节。
	Data string `json:"data"`
}

// encodeForJournal 把内容编码成可存储形态。
func encodeForJournal(content string) (storedContent, error) {
	if content == "" || len(content) < gzipThreshold {
		return storedContent{Encoding: encodingPlain, Data: content}, nil
	}

	var buffer bytes.Buffer
	writer, err := gzip.NewWriterLevel(&buffer, gzip.BestSpeed)
	if err != nil {
		return storedContent{}, fmt.Errorf("create gzip writer: %w", err)
	}
	if _, err := writer.Write([]byte(content)); err != nil {
		writer.Close()
		return storedContent{}, fmt.Errorf("gzip write: %w", err)
	}
	if err := writer.Close(); err != nil {
		return storedContent{}, fmt.Errorf("gzip close: %w", err)
	}

	compressed := buffer.Bytes()
	// 压缩后更大就用原文：高熵内容（已压缩过的、base64 的）会出现这种情况。
	if len(compressed) >= len(content) {
		return storedContent{Encoding: encodingPlain, Data: content}, nil
	}
	return storedContent{
		Encoding: encodingGzip,
		Data:     base64.StdEncoding.EncodeToString(compressed),
	}, nil
}

// decodeFromJournal 还原内容。
func decodeFromJournal(stored storedContent) (string, error) {
	switch stored.Encoding {
	case encodingPlain, "":
		return stored.Data, nil
	case encodingGzip:
		raw, err := base64.StdEncoding.DecodeString(stored.Data)
		if err != nil {
			return "", fmt.Errorf("decode journal content: %w", err)
		}
		reader, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return "", fmt.Errorf("open gzip journal content: %w", err)
		}
		defer reader.Close()
		content, err := io.ReadAll(reader)
		if err != nil {
			return "", fmt.Errorf("read gzip journal content: %w", err)
		}
		return string(content), nil
	default:
		return "", fmt.Errorf("未知的 journal 编码：%s", stored.Encoding)
	}
}

// journalEntryWire 是 JournalEntry 的线上形态：内容字段是 storedContent，
// 其余字段与 JournalEntry 一致。
//
// 用独立类型而不是在 JournalEntry 上实现 MarshalJSON：
// 后者需要处理"同一个字段有时是字符串、有时是对象"，读回来时无法判断。
// 独立 wire 类型让读写两侧都只有一种形态。
type journalEntryWire struct {
	ChangeID        string         `json:"changeId"`
	ChangeSetID     int64          `json:"changeSetId"`
	Path            string         `json:"path"`
	Op              string         `json:"op"`
	Content         *storedContent `json:"content,omitempty"`
	PreviousContent *storedContent `json:"previousContent"`
	PreviousExisted bool           `json:"previousExisted"`
	AppliedContent  *storedContent `json:"appliedContent"`
	AppliedExisted  bool           `json:"appliedExisted"`
	Overwritten     bool           `json:"overwritten"`
	AppliedAt       int64          `json:"appliedAt"`
	ProjectID       *int64         `json:"projectId"`
}

// toWire 把内存条目转成线上形态。
func (e JournalEntry) toWire() (journalEntryWire, error) {
	wire := journalEntryWire{
		ChangeID:        e.ChangeID,
		ChangeSetID:     e.ChangeSetID,
		Path:            e.Path,
		Op:              e.Op,
		PreviousExisted: e.PreviousExisted,
		AppliedExisted:  e.AppliedExisted,
		Overwritten:     e.Overwritten,
		AppliedAt:       e.AppliedAt,
		ProjectID:       e.ProjectID,
	}
	if e.Content != nil {
		encoded, err := encodeForJournal(*e.Content)
		if err != nil {
			return wire, err
		}
		wire.Content = &encoded
	}
	if e.PreviousContent != nil {
		encoded, err := encodeForJournal(*e.PreviousContent)
		if err != nil {
			return wire, err
		}
		wire.PreviousContent = &encoded
	}
	if e.AppliedContent != nil {
		encoded, err := encodeForJournal(*e.AppliedContent)
		if err != nil {
			return wire, err
		}
		wire.AppliedContent = &encoded
	}
	return wire, nil
}

// fromWire 把线上形态还原成内存条目。
func (w journalEntryWire) toEntry() (JournalEntry, error) {
	entry := JournalEntry{
		ChangeID:        w.ChangeID,
		ChangeSetID:     w.ChangeSetID,
		Path:            w.Path,
		Op:              w.Op,
		PreviousExisted: w.PreviousExisted,
		AppliedExisted:  w.AppliedExisted,
		Overwritten:     w.Overwritten,
		AppliedAt:       w.AppliedAt,
		ProjectID:       w.ProjectID,
	}
	decode := func(stored *storedContent) (*string, error) {
		if stored == nil {
			return nil, nil
		}
		value, err := decodeFromJournal(*stored)
		if err != nil {
			return nil, err
		}
		return &value, nil
	}
	var err error
	if entry.Content, err = decode(w.Content); err != nil {
		return entry, err
	}
	if entry.PreviousContent, err = decode(w.PreviousContent); err != nil {
		return entry, err
	}
	if entry.AppliedContent, err = decode(w.AppliedContent); err != nil {
		return entry, err
	}
	return entry, nil
}

// encodeEntry 序列化单条 journal 条目（一行）。
func encodeEntry(entry JournalEntry) ([]byte, error) {
	wire, err := entry.toWire()
	if err != nil {
		return nil, err
	}
	return json.Marshal(wire)
}

// decodeEntry 反序列化单条 journal 条目（一行）。
func decodeEntry(line []byte) (JournalEntry, error) {
	var wire journalEntryWire
	if err := json.Unmarshal(line, &wire); err != nil {
		return JournalEntry{}, err
	}
	return wire.toEntry()
}
