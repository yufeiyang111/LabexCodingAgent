// 同步模块的集中资源上限与可调参数。
//
// 与浏览器版 frontend/src/composables/sync/syncLimits.js 对齐：同一份语义，
// 但数值可以不同——daemon 没有浏览器内存配额，也不需要 IndexedDB 事务成本。
// 集中在这里而不是散落在各文件，是因为这些值会随真实项目规模调整，
// 散落之后无法回答「现在到底允许多大的批次」。
package sync

import "time"

// Limits 是单次同步批次的资源上限。
type Limits struct {
	// MaxFileBytes 单文件上限。与浏览器版同为 20 MiB：更大的单文件应该走
	// HTTP 数据面（design §3.1），而不是塞进一个 WSS 消息。
	MaxFileBytes int64
	// MaxBatchFiles 单批文件数上限。
	MaxBatchFiles int
	// MaxBatchBytes 单批总字节上限（内存保护：分片重组会同时持有整批内容）。
	MaxBatchBytes int64
	// MaxJournalEntries journal 条目上限，超过触发裁剪。
	MaxJournalEntries int
	// MaxJournalBytes journal 文件字节上限。
	MaxJournalBytes int64
	// JournalCommitInterval 每写多少个文件提交一次 journal。
	//
	// 与浏览器版同为 8。两个极端都不能走：每文件提交会让 journal 成为瓶颈；
	// 整批只提交一次则崩溃时丢失全部回退依据。
	JournalCommitInterval int
	// Shards 写盘分片数（design D-02）。
	//
	// 8 是 S0 实测的拐点：8 路把 1,312 ms 压到 380 ms，16 路只再降 6%。
	// 超过 8 之后收益被目录锁和磁盘队列吞掉。
	Shards int
	// ProgressMinInterval 两条 sync.progress 之间的最小间隔（FR-P-02）。
	//
	// 250ms 即 4 次/秒。逐文件上报会让 73 文件的同步产生 73 条消息，
	// 而网页的 status 轮询只有 1–2 次/秒——多出来的全部丢弃，只是占连接。
	// 阶段切换与终帧不受此限制（每次同步只有几条）。
	ProgressMinInterval time.Duration
}

// DefaultLimits 返回生产默认值。
func DefaultLimits() Limits {
	return Limits{
		MaxFileBytes:      20 * 1024 * 1024,
		MaxBatchFiles:     5000,
		MaxBatchBytes:     512 * 1024 * 1024,
		MaxJournalEntries: 10000,
		// MaxJournalBytes 是 journal 文件上限。
		//
		// 128 MiB 而不是浏览器版的 32 MiB：journal 现在存 gzip 压缩后的内容
		// （实测压缩率 21%），128 MiB 可覆盖约 600 MB 的项目。
		// 真实最大的项目是 209 MB（project 2，剔除依赖后），压缩后约 44 MB，
		// 留 3 倍余量。
		//
		// 为什么不再大：journal 上限的意义是"防止异常批次把磁盘写满"，
		// 不是"允许无限增长"。超过上限时 Trim 会从最旧条目开始裁剪，
		// 不影响新同步，只损失最旧条目的回退能力。
		MaxJournalBytes:       128 * 1024 * 1024,
		JournalCommitInterval: 8,
		Shards:                8,
		ProgressMinInterval:   250 * time.Millisecond,
	}
}

// TransportLimits 是传输层的三个阈值（design §3.1）。
//
// 与 Limits 分开：Limits 管"一批能有多大"，这里管"一次下发走哪条通道"。
// 放在同一文件是因为两者都是同步模块的可调参数，散落会让"现在的阈值是多少"
// 需要翻三个文件才能回答。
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

// 上传/下载票据与离线队列的时长参数，供 S3/S7 使用。
// 放在同一文件是因为它们同属「同步的时间维度」，分开会让读者以为可以独立调整。
const (
	// DownloadTicketTTL 下载票据有效期（design §3.1）。
	DownloadTicketTTL = 10 * time.Minute
	// OfflineQueueTTL 离线队列保留期，与 AgentSyncFeedProperties 的 7 天对齐。
	OfflineQueueTTL = 7 * 24 * time.Hour
	// MaxTrackedBatches 分片重组同时跟踪的批次数上限。
	//
	// 4 而不是无限：同一时刻只应有一个在传的 batch，多出来的只可能是对端
	// 复用 batch_id 或乱序投递；为它们无限分配缓冲会变成内存放大器。
	MaxTrackedBatches = 4
)

// normalize 把非法值（0 或负数）回落到默认值，避免调用方传入零值导致死循环或除零。
func (l Limits) normalize() Limits {
	defaults := DefaultLimits()
	if l.MaxFileBytes <= 0 {
		l.MaxFileBytes = defaults.MaxFileBytes
	}
	if l.MaxBatchFiles <= 0 {
		l.MaxBatchFiles = defaults.MaxBatchFiles
	}
	if l.MaxBatchBytes <= 0 {
		l.MaxBatchBytes = defaults.MaxBatchBytes
	}
	if l.MaxJournalEntries <= 0 {
		l.MaxJournalEntries = defaults.MaxJournalEntries
	}
	if l.MaxJournalBytes <= 0 {
		l.MaxJournalBytes = defaults.MaxJournalBytes
	}
	if l.JournalCommitInterval <= 0 {
		l.JournalCommitInterval = defaults.JournalCommitInterval
	}
	if l.Shards <= 0 {
		l.Shards = defaults.Shards
	}
	if l.ProgressMinInterval <= 0 {
		l.ProgressMinInterval = defaults.ProgressMinInterval
	}
	return l
}
