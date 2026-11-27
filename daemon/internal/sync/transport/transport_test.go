package transport

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func testTransportLimits() TransportLimits {
	return DefaultTransportLimits()
}

// 空载荷也要能成帧：total=0 的批次无法判断"收齐"，比"空包"更糟。
func TestSplitChunksEmptyPayloadYieldsOneFrame(t *testing.T) {
	frames, err := SplitChunks("ws", "b1", nil, testTransportLimits())
	if err != nil {
		t.Fatalf("SplitChunks: %v", err)
	}
	if len(frames) != 1 || frames[0].Total != 1 || frames[0].Seq != 0 || frames[0].Data != "" {
		t.Fatalf("unexpected frames: %+v", frames)
	}
}

// 分片必须能被重组器还原成逐字节相同的原始载荷。
func TestSplitThenReassembleRoundTrip(t *testing.T) {
	for _, size := range []int{1, 1023, 1024, 200 * 1024, 256 * 1024, 700 * 1024, 4 * 1024 * 1024} {
		payload := make([]byte, size)
		for i := range payload {
			payload[i] = byte(i*31 + 7)
		}
		frames, err := SplitChunks("ws", "b1", payload, testTransportLimits())
		if err != nil {
			t.Fatalf("size %d: SplitChunks: %v", size, err)
		}
		reassembler := NewReassembler(testTransportLimits(), 0)
		var got *ReassembledPackage
		for _, frame := range frames {
			pkg, missing, err := reassembler.Accept(frame)
			if err != nil {
				t.Fatalf("size %d seq %d: Accept: %v", size, frame.Seq, err)
			}
			if pkg != nil {
				got = pkg
				continue
			}
			if len(missing) == 0 {
				t.Fatalf("size %d seq %d: neither completed nor reported missing", size, frame.Seq)
			}
		}
		if got == nil {
			t.Fatalf("size %d: never completed", size)
		}
		if !bytes.Equal(got.Payload, payload) {
			t.Fatalf("size %d: payload mismatch (got %d bytes)", size, len(got.Payload))
		}
		if reassembler.Pending() != 0 {
			t.Fatalf("size %d: batch not released after completion", size)
		}
	}
}

// 这一条是真实的协议算术：256 KiB 原始数据 base64 后是 341 KiB，早已超过 256 KB 帧上限。
// 如果按 "chunk = 256 KiB" 切分，每一片都发不出去——而且要到线上才会发现。
func TestChunkFrameStaysUnderWSSFrameLimit(t *testing.T) {
	limits := testTransportLimits()
	payload := make([]byte, 4*1024*1024)
	frames, err := SplitChunks("ws", "b1", payload, limits)
	if err != nil {
		t.Fatalf("SplitChunks: %v", err)
	}
	for _, frame := range frames {
		// 最坏情况：信封里所有字符串字段都取到上限长度。这里用固定预算
		// ChunkFrameOverheadBytes 代替，并额外检查 data 字段本身不超预算。
		if int64(len(frame.Data)) > limits.WSSSingleFrameMaxBytes {
			t.Fatalf("seq %d: data field alone is %d bytes, over the %d frame limit",
				frame.Seq, len(frame.Data), limits.WSSSingleFrameMaxBytes)
		}
	}
	if peak := int64(len(frames[0].Data)) + limits.ChunkFrameOverheadBytes; peak > limits.WSSSingleFrameMaxBytes {
		t.Fatalf("frame with overhead is %d bytes, over the %d limit", peak, limits.WSSSingleFrameMaxBytes)
	}
}

// 超过 HTTP 阈值必须显式拒绝，而不是"多切几片"。切下去会得到几百片，
// 重组缓冲和丢片重传都会失控——这正是分流规则存在的原因。
func TestSplitChunksRefusesPayloadAboveHTTPThreshold(t *testing.T) {
	limits := testTransportLimits()
	payload := make([]byte, limits.HTTPThresholdBytes+1)
	if _, err := SplitChunks("ws", "b1", payload, limits); !errors.Is(err, ErrPayloadRequiresHTTP) {
		t.Fatalf("want ErrPayloadRequiresHTTP, got %v", err)
	}
}

func TestSelectChannelBoundaries(t *testing.T) {
	limits := testTransportLimits()
	cases := []struct {
		name  string
		bytes int64
		want  ChannelKind
	}{
		{"empty", 0, ChannelWSSSingle},
		{"just under single frame", limits.WSSSingleFrameMaxBytes - 1, ChannelWSSSingle},
		{"exactly single frame", limits.WSSSingleFrameMaxBytes, ChannelWSSChunked},
		{"mid range", 1024 * 1024, ChannelWSSChunked},
		{"exactly http threshold", limits.HTTPThresholdBytes, ChannelWSSChunked},
		{"just over http threshold", limits.HTTPThresholdBytes + 1, ChannelHTTP},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := SelectChannel(testCase.bytes, limits); got != testCase.want {
				t.Fatalf("%d bytes: want %s, got %s", testCase.bytes, testCase.want, got)
			}
		})
	}
}

// 缺片必须只报缺失的 seq，让调用方重传这几片而不是整批。
func TestReassemblerReportsOnlyMissingSeqs(t *testing.T) {
	limits := testTransportLimits()
	payload := make([]byte, 900*1024)
	frames, err := SplitChunks("ws", "b1", payload, limits)
	if err != nil {
		t.Fatalf("SplitChunks: %v", err)
	}
	if len(frames) < 3 {
		t.Fatalf("expected at least 3 frames, got %d", len(frames))
	}
	reassembler := NewReassembler(limits, 0)
	var missing []int
	for index, frame := range frames {
		if index == 1 {
			continue // 故意丢掉第二片
		}
		_, gaps, err := reassembler.Accept(frame)
		if err != nil {
			t.Fatalf("Accept seq %d: %v", frame.Seq, err)
		}
		missing = gaps
	}
	if len(missing) != 1 || missing[0] != 1 {
		t.Fatalf("want [1], got %v", missing)
	}
	// 重传那一片后必须立刻收齐。
	pkg, remaining, err := reassembler.Accept(frames[1])
	if err != nil {
		t.Fatalf("Accept retransmit: %v", err)
	}
	if remaining != nil || pkg == nil {
		t.Fatalf("retransmit did not complete the batch: pkg=%v remaining=%v", pkg, remaining)
	}
	if !bytes.Equal(pkg.Payload, payload) {
		t.Fatal("reassembled payload differs from original")
	}
}

// 重复投递同一片且内容相同是正常现象（WSS 重连会重发未确认的片），必须幂等。
func TestReassemblerAcceptsDuplicateIdenticalChunk(t *testing.T) {
	limits := testTransportLimits()
	frames, err := SplitChunks("ws", "b1", make([]byte, 600*1024), limits)
	if err != nil {
		t.Fatalf("SplitChunks: %v", err)
	}
	reassembler := NewReassembler(limits, 0)
	if _, _, err := reassembler.Accept(frames[0]); err != nil {
		t.Fatalf("first Accept: %v", err)
	}
	if _, missing, err := reassembler.Accept(frames[0]); err != nil || len(missing) == 0 {
		t.Fatalf("duplicate Accept: err=%v missing=%v", err, missing)
	}
}

// 同一 seq 两份不同内容无法判断哪份正确，必须失败而不是"用后到的覆盖"。
func TestReassemblerRejectsConflictingDuplicate(t *testing.T) {
	limits := testTransportLimits()
	frames, err := SplitChunks("ws", "b1", make([]byte, 600*1024), limits)
	if err != nil {
		t.Fatalf("SplitChunks: %v", err)
	}
	reassembler := NewReassembler(limits, 0)
	if _, _, err := reassembler.Accept(frames[0]); err != nil {
		t.Fatalf("first Accept: %v", err)
	}
	tampered := frames[0]
	other := []byte("different content")
	tampered.Data = base64.StdEncoding.EncodeToString(other)
	tampered.Checksum = chunkChecksum(other)
	if _, _, err := reassembler.Accept(tampered); !errors.Is(err, ErrChunkConflict) {
		t.Fatalf("want ErrChunkConflict, got %v", err)
	}
}

// 校验和不符只需重传该片，而不用丢弃整包。
func TestReassemblerRejectsCorruptChunk(t *testing.T) {
	limits := testTransportLimits()
	frames, err := SplitChunks("ws", "b1", make([]byte, 600*1024), limits)
	if err != nil {
		t.Fatalf("SplitChunks: %v", err)
	}
	reassembler := NewReassembler(limits, 0)
	corrupt := frames[0]
	corrupt.Checksum = "deadbeef"
	if _, _, err := reassembler.Accept(corrupt); !errors.Is(err, ErrChunkCorrupt) {
		t.Fatalf("want ErrChunkCorrupt, got %v", err)
	}
	// 坏片不能污染状态：重传正确内容后仍能正常推进。
	if _, _, err := reassembler.Accept(frames[0]); err != nil {
		t.Fatalf("Accept after corrupt: %v", err)
	}
}

func TestReassemblerRejectsOutOfRangeSeq(t *testing.T) {
	limits := testTransportLimits()
	reassembler := NewReassembler(limits, 0)
	for _, frame := range []ChunkFrame{
		{BatchID: "b1", Seq: -1, Total: 2},
		{BatchID: "b1", Seq: 2, Total: 2},
		{BatchID: "b1", Seq: 0, Total: 0},
	} {
		if _, _, err := reassembler.Accept(frame); err == nil {
			t.Fatalf("accepted invalid frame %+v", frame)
		}
	}
}

// total 必须在收第一片时就校验，否则伪造的 total 会让重组器先失败在分配上。
func TestReassemblerRejectsAbsurdTotal(t *testing.T) {
	limits := testTransportLimits()
	reassembler := NewReassembler(limits, 0)
	maximum := limits.ChunkCount(limits.HTTPThresholdBytes)
	frame := ChunkFrame{BatchID: "b1", Seq: 0, Total: maximum + 1,
		Data: base64.StdEncoding.EncodeToString([]byte("x")), Checksum: chunkChecksum([]byte("x"))}
	if _, _, err := reassembler.Accept(frame); err == nil {
		t.Fatalf("accepted total %d above maximum %d", frame.Total, maximum)
	}
}

// 同时跟踪的批次数必须有上限：对端复用 batch_id 或乱序投递时，
// 无上限的 map 就是内存放大器。
func TestReassemblerCapsTrackedBatches(t *testing.T) {
	limits := testTransportLimits()
	reassembler := NewReassembler(limits, 0)
	frame := ChunkFrame{Seq: 0, Total: 2,
		Data: base64.StdEncoding.EncodeToString([]byte("x")), Checksum: chunkChecksum([]byte("x"))}
	for index := 0; index < MaxTrackedBatches; index++ {
		frame.BatchID = fmt.Sprintf("b%d", index)
		if _, _, err := reassembler.Accept(frame); err != nil {
			t.Fatalf("Accept batch %d: %v", index, err)
		}
	}
	frame.BatchID = "overflow"
	if _, _, err := reassembler.Accept(frame); !errors.Is(err, ErrTooManyBatches) {
		t.Fatalf("want ErrTooManyBatches, got %v", err)
	}
}

// 超过批次字节上限必须在收片过程中就失败，而不是等全部到齐再发现装不下。
func TestReassemblerEnforcesByteLimit(t *testing.T) {
	limits := testTransportLimits()
	payload := make([]byte, 600*1024)
	frames, err := SplitChunks("ws", "b1", payload, limits)
	if err != nil {
		t.Fatalf("SplitChunks: %v", err)
	}
	reassembler := NewReassembler(limits, 1024)
	var lastErr error
	for _, frame := range frames {
		if _, _, err := reassembler.Accept(frame); err != nil {
			lastErr = err
			break
		}
	}
	if !errors.Is(lastErr, ErrPackageTooLarge) {
		t.Fatalf("want ErrPackageTooLarge, got %v", lastErr)
	}
	if reassembler.Pending() != 0 {
		t.Fatal("oversized batch must be released")
	}
}

func TestReassemblerDropReleasesMemory(t *testing.T) {
	limits := testTransportLimits()
	frames, err := SplitChunks("ws", "b1", make([]byte, 600*1024), limits)
	if err != nil {
		t.Fatalf("SplitChunks: %v", err)
	}
	reassembler := NewReassembler(limits, 0)
	if _, _, err := reassembler.Accept(frames[0]); err != nil {
		t.Fatalf("Accept: %v", err)
	}
	reassembler.Drop("b1")
	if reassembler.Pending() != 0 {
		t.Fatal("Drop did not release the batch")
	}
	if missing := reassembler.Missing("b1"); missing != nil {
		t.Fatalf("Missing after Drop: %v", missing)
	}
}

// 分片总数必须与载荷和片长严格对应，不能出现少一帧（会永远收不齐）。
func TestChunkCountMatchesSplit(t *testing.T) {
	limits := testTransportLimits()
	for _, size := range []int64{1, 1000, 256 * 1024, 1000 * 1024, 4 * 1024 * 1024} {
		frames, err := SplitChunks("ws", "b1", make([]byte, size), limits)
		if err != nil {
			t.Fatalf("size %d: %v", size, err)
		}
		if want := limits.ChunkCount(size); int64(len(frames)) != int64(want) {
			t.Fatalf("size %d: ChunkCount said %d, Split made %d", size, want, len(frames))
		}
	}
}

// 分片内容不能是原始字节直接塞进字符串——那样 JSON 会产出非法 UTF-8。
func TestChunkDataSurvivesJSONEncoding(t *testing.T) {
	limits := testTransportLimits()
	payload := make([]byte, 300*1024)
	for i := range payload {
		payload[i] = byte(i % 256) // 覆盖 0x00–0xFF 全部取值
	}
	frames, err := SplitChunks("ws", "b1", payload, limits)
	if err != nil {
		t.Fatalf("SplitChunks: %v", err)
	}
	for _, frame := range frames {
		if strings.ContainsRune(frame.Data, '\x00') {
			t.Fatal("chunk data contains a raw NUL byte")
		}
		if _, err := base64.StdEncoding.DecodeString(frame.Data); err != nil {
			t.Fatalf("seq %d: data is not valid base64: %v", frame.Seq, err)
		}
	}
}
