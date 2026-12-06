// 唯一职责（chunk.go）：把输出按字节上限切成满足协议的分片，且不切断 UTF-8 字符。
package exec

import "unicode/utf8"

// SplitOutput 把一段完整输出切成 cmd.output 分片。
//
// 分片按字节上限切割：协议限制的是帧内 data 的字节数，不是字符数。
// 切点回退到 rune 边界，否则对端会把半个汉字当成替换字符——
// 输出要进 Agent 上下文并显示给用户，不能是坏字符。
//
// payloadMax 非正、或输出为空时返回 nil：没有内容就没有分片可发。
func SplitOutput(commandID string, stream Stream, data string, payloadMax int) []Chunk {
	if payloadMax <= 0 || data == "" {
		return nil
	}
	chunks := make([]Chunk, 0, (len(data)+payloadMax-1)/payloadMax)
	seq := 0
	for offset := 0; offset < len(data); {
		end := offset + payloadMax
		if end >= len(data) {
			end = len(data)
		} else {
			end = runeBoundaryAt(data, offset, end)
		}
		chunks = append(chunks, Chunk{
			CommandID: commandID,
			Seq:       seq,
			Stream:    stream,
			Data:      data[offset:end],
		})
		seq++
		offset = end
	}
	return chunks
}

// runeBoundaryAt 把切点调整到不切开多字节字符的位置。
//
// 优先往前退到 rune 起点。若单个 rune 比 payloadMax 还长（payloadMax < 4 才会发生），
// 退到起点就会得到空片并死循环，此时改为往后越过这一个 rune，宁可超限也不产生坏字符。
func runeBoundaryAt(data string, start, end int) int {
	for end > start && !utf8.RuneStart(data[end]) {
		end--
	}
	if end > start {
		return end
	}
	_, size := utf8.DecodeRuneInString(data[start:])
	return start + size
}

// Chunks 把终态输出按协议切成 cmd.output 分片序列。
//
// seq 在同一条命令内跨 stdout/stderr 连续递增：协议以 (command_id, seq) 标识片序，
// 两路各自从 0 开始会让对端无法判断整体顺序。stdout 在前、stderr 在后，
// 与"先看到普通输出、再看错误输出"的阅读顺序一致，也保证同一输入产出确定的片序。
//
// payloadMax 非正时回落到协议上限 ChunkPayloadMaxBytes。
func (r Result) Chunks(payloadMax int) []Chunk {
	if payloadMax <= 0 {
		payloadMax = ChunkPayloadMaxBytes
	}
	chunks := SplitOutput(r.CommandID, StreamStdout, r.Stdout, payloadMax)
	for _, chunk := range SplitOutput(r.CommandID, StreamStderr, r.Stderr, payloadMax) {
		chunk.Seq = len(chunks)
		chunks = append(chunks, chunk)
	}
	return chunks
}
