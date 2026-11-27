// types.go 定义批次应用的数据契约。
//
// 这些类型是 daemon 与云端协议的交界：字段名对应 WSS 消息里的 JSON 键，
// 改动会影响 S3 的传输层。放在单独文件是为了让契约一眼可见，
// 不必在 600 行的编排逻辑里翻找。
package applier

import (
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/journal"
)

// ChangeFile 是一个待应用的文件变更。
type ChangeFile struct {
	ChangeID string
	// ChangeSetID 是所属集合，决定应用顺序与游标。
	ChangeSetID int64
	Path        string
	// ChangeType 取 create | modify | delete（与后端 AgentSyncFeedService 一致）。
	ChangeType string
	// Status 属于 rejected/undone/failed 时不得写盘。
	Status string
	// BeforeContent / AfterContent 为 nil 表示"没有内容"，
	// 与空串（文件为空）是两个不同的事实。
	BeforeContent   *string
	AfterContent    *string
	BeforeExisted   bool
	BeforeTruncated bool
	AfterTruncated  bool
}

// ChangeSet 是一组原子应用的变更。
// 一个集合内任一文件失败，整个集合不完整，游标不推进。
type ChangeSet struct {
	ChangeSetID int64
	Files       []ChangeFile
}

// BatchResult 是一次批次应用的结果。
type BatchResult struct {
	// Applied 实际写盘的文件数（合并后的写入次数）。
	Applied int
	// Steps 全部判定为可写的步骤（未合并），供审计与诊断。
	Steps []AppliedStep
	// Conflicts 冲突列表（按路径去重）。
	Conflicts []Conflict
	// Skipped 跳过列表。
	Skipped []Skip
	// Cursor 应用后的游标：连续完整应用的最后一个 change-set。
	Cursor int64
	// CompletedChangeSets 可以推进游标的集合 id 列表。
	CompletedChangeSets []int64
	// JournalEntries 本次新增的 journal 条目（供调用方持久化）。
	JournalEntries []journal.JournalEntry
	// Failures 写盘失败的路径与原因。
	Failures []ApplyFailure
	// VerifyTime / ApplyTime 是 FR-P-01 要求的两段写盘侧耗时：
	// 判定（读本地 + verdict）与写入（分片并行落盘）分别累计。
	// 分开记是因为两者的瓶颈不同——判定是 CPU + 读，写入是 fsync 等待，
	// 合成一个数字就看不出该优化哪一段。
	VerifyTime time.Duration
	ApplyTime  time.Duration
}

// ProgressEvent 是"又处理完了若干个文件条目"的通知（FR-P-02）。
//
// Applied 是累计已处理条目数，Total 是本批条目总数。写入、跳过、冲突都算
// "处理过"：进度要能走到 Total，否则一个 200 条删除变更落在空目录的批次
// 会永远停在 13%，而实际上它早就做完了。
type ProgressEvent struct {
	Applied     int
	Total       int
	Path        string
	ChangeSetID int64
}

// AppliedStep 是一条已判定为可写的步骤（诊断用，不含内容）。
type AppliedStep struct {
	Path        string
	ChangeID    string
	ChangeSetID int64
	Op          string
	Overwritten bool
}

// Conflict 是一个冲突判定。
type Conflict struct {
	Path   string
	Reason ConflictReason
}

// Skip 是一个跳过判定。
type Skip struct {
	Path   string
	Reason string
}

// ApplyFailure 是写盘失败的记录。
type ApplyFailure struct {
	Path string
	Err  error
}

// BatchApplier 应用一批 change-set。
type BatchApplier struct {
	Applier *Applier
	Journal *journal.Journal
	Limits  Limits
	Policy  string // strict | skip | overwrite
	// OnProgress 每处理完文件条目时调用，可为 nil。可能从多个分片 goroutine 并发调用，
	// 接收方必须自己保证并发安全。
	OnProgress func(ProgressEvent)
}

// ConflictPolicy 取值，与浏览器版 CONFLICT_POLICIES 一致。
const (
	PolicyStrict    = "strict"
	PolicySkip      = "skip"
	PolicyOverwrite = "overwrite"
)

// changeSetPlan 是一个 change-set 的判定结果。
type changeSetPlan struct {
	steps     []plannedStep
	conflicts []Conflict
	skipped   []Skip
	total     int
	blocked   bool
}

// plannedStep 是一个待写入步骤，带上判定阶段读到的本地状态。
type plannedStep struct {
	path        string
	changeID    string
	changeSetID int64
	op          string
	content     []byte
	// previousContent / previousExisted 是**这条步骤执行前**的状态。
	previousContent *string
	previousExisted bool
	// baselineContent / baselineExisted 是**整个批次开始前**的状态。
	//
	// 为什么需要两份：判定阶段会把自己产出的步骤写回本地视图（否则同一批次里
	// 的第二条变更会基于过期状态判定）。一旦写回，后续步骤读到的
	// previousContent 就是"上一步的结果"而不是"同步前的内容"。
	// 回退需要的是后者——把文件恢复成同步开始前的样子。
	baselineContent *string
	baselineExisted bool
	overwritten     bool
	// coalescedCount 这条合并步骤覆盖了几条原始变更；0 表示未参与合并。
	coalescedCount int
}
