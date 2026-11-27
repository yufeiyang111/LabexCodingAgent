// transport.go 决定一次同步载荷走哪条通道，并负责 WSS 分片的切分与重组。
//
// 分流依据是**序列化后的总字节数**，不是「首次/增量」（design D-03）：
// 新建项目可能只有 650 B，而批量重构一次能改上千文件，阶段不是数据量的代理。
//
// 本文件不解析业务内容：分片里装的是 sync.batch 的原始 JSON 字节，
// 由 applier_batch 在重组完成、整体哈希通过之后才解析。
package transport

import (
	"encoding/base64"
	"errors"
	"fmt"
	"hash/crc32"
	"sort"
)

// ChannelKind 是一次下发的通道选择。
type ChannelKind string

const (
	// ChannelWSSSingle 单帧直发：未触及协议单消息上限，零握手成本。
	ChannelWSSSingle ChannelKind = "wss-single"
	// ChannelWSSChunked 同一条 WSS 连接内分片：片数可控，避免新建连接。
	ChannelWSSChunked ChannelKind = "wss-chunked"
	// ChannelHTTP 独立 HTTP 下载：分片数超过阈值后，重组与按片重传的成本高于建连。
	ChannelHTTP ChannelKind = "http"
)

// ErrPayloadRequiresHTTP 表示载荷超过 WSS 阈值，必须改走 HTTP 下载。
//
// 这是一个**分界错误而不是故障**：调用方拿到它应当去申请下载票据，
// 而不是重试分片。让分片函数自己拒绝，是因为「超过 4 MiB 走 HTTP」这条规则
// 只能有一个执行点，散在调用方就会有一处漏掉。
var ErrPayloadRequiresHTTP = errors.New("payload requires http download channel")

// ErrChunkCorrupt 表示单片内容与随帧校验和不符，应只重传该片。
var ErrChunkCorrupt = errors.New("chunk checksum mismatch")

// ErrChunkConflict 表示同一 seq 收到了两份不同内容，无法判断哪份正确。
var ErrChunkConflict = errors.New("chunk conflict on the same seq")

// ErrTooManyBatches 表示同时跟踪的批次超过上限（对端复用了 batch_id 或乱序投递）。
var ErrTooManyBatches = errors.New("too many in-flight batches")

// ErrPackageTooLarge 表示重组后的载荷超过内存保护上限。
var ErrPackageTooLarge = errors.New("package exceeds batch byte limit")

// SelectChannel 按载荷字节数选择通道。边界取闭区间下沿：
// 恰好 256 KiB 已经不能单帧发送，恰好 4 MiB 仍然分片。
func SelectChannel(payloadBytes int64, limits TransportLimits) ChannelKind {
	if payloadBytes < limits.WSSSingleFrameMaxBytes {
		return ChannelWSSSingle
	}
	if payloadBytes <= limits.HTTPThresholdBytes {
		return ChannelWSSChunked
	}
	return ChannelHTTP
}

// ChunkFrame 是 sync.batch.chunk 的线上格式。
//
// data 是 base64 而不是原始字节：信封是 JSON 文本帧，二进制必须先编码。
// 这一步的直接后果是 4/3 膨胀，也是 MaxChunkPayloadBytes 不能等于
// 单帧上限的原因。
type ChunkFrame struct {
	WorkspaceID string `json:"workspace_id"`
	BatchID     string `json:"batch_id"`
	Seq         int    `json:"seq"`
	Total       int    `json:"total"`
	Data        string `json:"data"`
	Checksum    string `json:"checksum"`
}

// SplitChunks 把载荷切成可逐帧发送的分片。
//
// 返回的错误只有 ErrPayloadRequiresHTTP：载荷过大不是"切多一点"就能解决的，
// 继续切会得到一个几百片的批次，重组缓冲和丢片重传都会失控。
func SplitChunks(workspaceID, batchID string, payload []byte, limits TransportLimits) ([]ChunkFrame, error) {
	if int64(len(payload)) > limits.HTTPThresholdBytes {
		return nil, fmt.Errorf("%w: %d bytes exceeds %d",
			ErrPayloadRequiresHTTP, len(payload), limits.HTTPThresholdBytes)
	}
	chunkBytes := limits.MaxChunkPayloadBytes()
	if chunkBytes <= 0 {
		return nil, fmt.Errorf("%w: transport limits leave no room for chunk data", ErrPayloadRequiresHTTP)
	}
	if len(payload) == 0 {
		// 空载荷也用一帧表达，避免 total=0 这种无法判"收齐"的形状。
		return []ChunkFrame{{WorkspaceID: workspaceID, BatchID: batchID, Seq: 0, Total: 1,
			Data: "", Checksum: chunkChecksum(nil)}}, nil
	}
	total := int((int64(len(payload)) + chunkBytes - 1) / chunkBytes)
	frames := make([]ChunkFrame, 0, total)
	for seq := 0; seq < total; seq++ {
		start := seq * int(chunkBytes)
		end := start + int(chunkBytes)
		if end > len(payload) {
			end = len(payload)
		}
		part := payload[start:end]
		frames = append(frames, ChunkFrame{
			WorkspaceID: workspaceID,
			BatchID:     batchID,
			Seq:         seq,
			Total:       total,
			Data:        base64.StdEncoding.EncodeToString(part),
			Checksum:    chunkChecksum(part),
		})
	}
	return frames, nil
}

// ReassembledPackage 是所有分片到齐并通过校验后的载荷。
type ReassembledPackage struct {
	WorkspaceID string
	BatchID     string
	Payload     []byte
}

// Reassembler 按批重组分片，支持缺片重传。
//
// 它是**有状态的**：缺片时保留已到达的分片并回一个 missing 列表，
// 调用方只需重发这些 seq。把状态放在这里而不是调用方，
// 是因为"已收哪些片"必须和"总片数"一起校验才对得上。
type Reassembler struct {
	transport TransportLimits
	maxBytes  int64
	batches   map[string]*partialBatch
}

type partialBatch struct {
	workspaceID string
	total       int
	parts       map[int][]byte
	size        int64
}

// NewReassembler 创建重组器。maxBytes <= 0 时取 DefaultReassemblerMaxBytes。
func NewReassembler(transport TransportLimits, maxBytes int64) *Reassembler {
	if maxBytes <= 0 {
		maxBytes = DefaultReassemblerMaxBytes
	}
	return &Reassembler{transport: transport, maxBytes: maxBytes, batches: map[string]*partialBatch{}}
}

// Accept 收下一片。
//
// 三种返回：
//   - pkg != nil：收齐了，payload 已按 seq 顺序拼好；
//   - missing != nil：还没收齐，missing 是需要重传的 seq（升序）；
//   - err != nil：这一片不可用，调用方应重传该 seq（ErrChunkCorrupt）或整批放弃。
//
// 重复投递同一 seq 且内容相同视为幂等成功——WSS 重连后对端会重发未确认的片，
// 报冲突会让一次正常重连变成失败。
func (r *Reassembler) Accept(frame ChunkFrame) (*ReassembledPackage, []int, error) {
	if frame.Total <= 0 {
		return nil, nil, fmt.Errorf("chunk total must be positive, got %d", frame.Total)
	}
	if frame.Seq < 0 || frame.Seq >= frame.Total {
		return nil, nil, fmt.Errorf("chunk seq %d out of range [0,%d)", frame.Seq, frame.Total)
	}
	// total 决定要分配多少槽位，必须在收第一片时校验上界：
	// 否则一个伪造的 total=2^31 就能让重组器在没有收到任何数据前先失败在分配上。
	if maxFrames := r.transport.ChunkCount(r.transport.HTTPThresholdBytes); frame.Total > maxFrames {
		return nil, nil, fmt.Errorf("chunk total %d exceeds maximum %d for this transport", frame.Total, maxFrames)
	}
	part, err := base64.StdEncoding.DecodeString(frame.Data)
	if err != nil {
		return nil, nil, fmt.Errorf("chunk %d base64: %w", frame.Seq, err)
	}
	if chunkChecksum(part) != frame.Checksum {
		return nil, nil, fmt.Errorf("%w: seq %d", ErrChunkCorrupt, frame.Seq)
	}

	batch := r.batches[frame.BatchID]
	if batch == nil {
		if len(r.batches) >= MaxTrackedBatches {
			return nil, nil, fmt.Errorf("%w: %d batches in flight", ErrTooManyBatches, len(r.batches))
		}
		batch = &partialBatch{workspaceID: frame.WorkspaceID, total: frame.Total, parts: map[int][]byte{}}
		r.batches[frame.BatchID] = batch
	} else if batch.total != frame.Total {
		return nil, nil, fmt.Errorf("chunk total changed mid-batch: %d then %d", batch.total, frame.Total)
	}

	if existing, ok := batch.parts[frame.Seq]; ok {
		if string(existing) != string(part) {
			return nil, nil, fmt.Errorf("%w: seq %d", ErrChunkConflict, frame.Seq)
		}
	} else {
		batch.size += int64(len(part))
		if batch.size > r.maxBytes {
			delete(r.batches, frame.BatchID)
			return nil, nil, fmt.Errorf("%w: %d bytes exceeds %d", ErrPackageTooLarge, batch.size, r.maxBytes)
		}
		batch.parts[frame.Seq] = part
	}

	if len(batch.parts) < batch.total {
		return nil, missingSeqs(batch), nil
	}
	payload := make([]byte, 0, batch.size)
	for seq := 0; seq < batch.total; seq++ {
		payload = append(payload, batch.parts[seq]...)
	}
	delete(r.batches, frame.BatchID)
	return &ReassembledPackage{WorkspaceID: batch.workspaceID, BatchID: frame.BatchID, Payload: payload}, nil, nil
}

// Missing 返回某批次当前缺失的 seq；批次不存在时返回 nil。
func (r *Reassembler) Missing(batchID string) []int {
	batch := r.batches[batchID]
	if batch == nil {
		return nil
	}
	return missingSeqs(batch)
}

// Drop 放弃某批次并释放已收分片。用于"连续失败"或用户取消。
func (r *Reassembler) Drop(batchID string) {
	delete(r.batches, batchID)
}

// Pending 返回正在跟踪的批次数，供诊断。
func (r *Reassembler) Pending() int {
	return len(r.batches)
}

func missingSeqs(batch *partialBatch) []int {
	missing := make([]int, 0, batch.total-len(batch.parts))
	for seq := 0; seq < batch.total; seq++ {
		if _, ok := batch.parts[seq]; !ok {
			missing = append(missing, seq)
		}
	}
	sort.Ints(missing)
	return missing
}

// chunkChecksum 是分片级校验和。
//
// 它存在的唯一理由是**把失败的处理粒度降到一个分片**：TLS 已经保证传输不被篡改，
// 但重连重发、乱序投递、调用方拼接错误仍会产出"seq 对、内容错"的分片。
// 没有它，只能在整包哈希失败后丢弃全部已下载内容。
// 用 CRC32 而不是 SHA-256：这里只判"是不是同一份数据"，不承担任何安全职责。
func chunkChecksum(part []byte) string {
	return fmt.Sprintf("%08x", crc32.ChecksumIEEE(part))
}
