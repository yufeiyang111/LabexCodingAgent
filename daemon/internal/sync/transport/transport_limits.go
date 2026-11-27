// transport_limits.go 定义传输通道阈值、分片预算与票据时效参数。
package transport

import "time"

// TransportLimits 是传输层的三个阈值（design §3.1）。
type TransportLimits struct {
	// WSSSingleFrameMaxBytes 单帧硬上限。协议 §3 规定单消息 ≤ 256KB，不可调高；
	// 调低会让本可单帧发送的载荷白白多切一片。
	WSSSingleFrameMaxBytes int64
	// ChunkFrameOverheadBytes 一片分片帧里除数据外的开销上界：
	// 信封（id/type/ts/idempotency_key）+ payload 的 workspace_id/batch_id/seq/total/checksum
	// + JSON 标点。实测约 300 字节，取 1 KiB 留余量。
	ChunkFrameOverheadBytes int64
	// HTTPThresholdBytes 超过则改走独立 HTTP 下载。
	//
	// 定值依据不是"16 片"这个数字，而是**重组缓冲的内存上界**：
	// 分片重组必须同时持有整个包，4 MiB 是可控与连接复用收益的平衡点。
	HTTPThresholdBytes int64
}

// DefaultTransportLimits 返回生产默认值。
func DefaultTransportLimits() TransportLimits {
	return TransportLimits{
		WSSSingleFrameMaxBytes:  256 * 1024,
		ChunkFrameOverheadBytes: 1024,
		HTTPThresholdBytes:      4 * 1024 * 1024,
	}
}

// MaxChunkPayloadBytes 是一片数据的原始字节上限。
//
// 分片帧是 JSON 文本帧，数据字段要 base64，膨胀 4/3。所以「chunk = 256 KiB」
// 是不成立的：256 KiB 原始数据编码后是 341 KiB，直接超过 256 KB 帧上限。
// 正确算法是先扣信封开销，再按膨胀比折回，并向下取整到 3 的倍数使 base64 无填充。
func (t TransportLimits) MaxChunkPayloadBytes() int64 {
	budget := t.WSSSingleFrameMaxBytes - t.ChunkFrameOverheadBytes
	if budget <= 0 {
		return 0
	}
	return budget / 4 * 3
}

// ChunkCount 返回把一个载荷切成多少片。0 字节返回 0 片。
func (t TransportLimits) ChunkCount(payloadBytes int64) int {
	chunk := t.MaxChunkPayloadBytes()
	if payloadBytes <= 0 || chunk <= 0 {
		return 0
	}
	return int((payloadBytes + chunk - 1) / chunk)
}

// 传输与重组时间/内存边界常量，与 applier.Limits.MaxBatchBytes 保持对齐。
const (
	// DownloadTicketTTL 下载票据有效期（design §3.1）。
	DownloadTicketTTL = 10 * time.Minute
	// OfflineQueueTTL 离线队列保留期，与 AgentSyncFeedProperties 的 7 天对齐。
	OfflineQueueTTL = 7 * 24 * time.Hour
	// MaxTrackedBatches 分片重组同时跟踪的批次数上限。
	MaxTrackedBatches = 4
	// DefaultReassemblerMaxBytes 未显式指定 maxBytes 时分片重组器的默认内存保护上限（512 MiB）。
	DefaultReassemblerMaxBytes int64 = 512 * 1024 * 1024
)
