// 同步写盘与批次模块的集中资源上限与可调参数。
//
// 与浏览器版 frontend/src/composables/sync/syncLimits.js 对齐：同一份语义，
// 但数值可以不同——daemon 没有浏览器内存配额，也不需要 IndexedDB 事务成本。
// 传输层阈值拆在 internal/sync/transport/transport_limits.go。
package applier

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

// Normalize 把非法值（0 或负数）回落到默认值，避免调用方传入零值导致死循环或除零。
func (l Limits) Normalize() Limits {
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
