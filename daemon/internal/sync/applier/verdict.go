// Package sync 把云端下发的变更落到本地工作目录。
//
// verdict.go 是浏览器版 frontend/src/composables/sync/syncFileVerdict.js 的
// 逐条对应实现。两端的正确性由 shared/sync-verdict-vectors.json 约束：
// 同一份向量，两端各自跑，任何一侧改动判定顺序都会让另一侧红。
package applier

// ConflictReason 是「不能安全写入」的原因码。
// 取值必须与 JS 版 CONFLICT_REASONS 完全一致——它出现在协议消息里。
type ConflictReason string

const (
	ReasonMissingLocal      ConflictReason = "missing-local"
	ReasonContentDrift      ConflictReason = "content-drift"
	ReasonLocalOccupied     ConflictReason = "local-occupied"
	ReasonTruncatedBaseline ConflictReason = "truncated-baseline"
	ReasonTruncatedTarget   ConflictReason = "truncated-target"
	ReasonProbeUnknown      ConflictReason = "probe-unknown"
)

// SkipReason 是「无需写入」的原因码。
type SkipReason string

const (
	SkipAlreadyAbsent  SkipReason = "already-absent"
	SkipAlreadyApplied SkipReason = "already-applied"
	SkipBinaryContent  SkipReason = "binary-content"
)

// Op 是实际要执行的写盘动作。
type Op string

const (
	OpWrite  Op = "write"
	OpDelete Op = "delete"
)

// Kind 区分三种判定结果。
type Kind string

const (
	KindSkip     Kind = "skip"
	KindConflict Kind = "conflict"
	KindStep     Kind = "step"
)

// FileEntry 是要判定的变更条目。
// 字段与 Go 侧接收的 JSON 对齐，大小写无关地由调用方填充。
type FileEntry struct {
	ChangeType      string
	BeforeExisted   bool
	BeforeContent   *string
	AfterContent    *string
	BeforeTruncated bool
	AfterTruncated  bool
}

// LocalState 是本地文件的当前视图。
//
// 注意 Unknown 与 Exists 是两个独立信号：
// Unknown 由归一层在「探针读不出该路径」时置位；Exists=false 只表示确定不存在。
// 归一层负责把探针的 exists=null 转成 Unknown=true（见 localView）。
type LocalState struct {
	Exists         bool
	Content        *string
	Unknown        bool
	CreatedInBatch bool
	Delivered      bool
}

// Verdict 是 classifyFile 的返回。
type Verdict struct {
	Kind   Kind
	Reason string // Kind=skip/conflict 时有效
	Op     Op     // Kind=step 时有效
}

func skip(reason SkipReason) Verdict {
	return Verdict{Kind: KindSkip, Reason: string(reason)}
}

func conflict(reason ConflictReason) Verdict {
	return Verdict{Kind: KindConflict, Reason: string(reason)}
}

func step(op Op) Verdict {
	return Verdict{Kind: KindStep, Op: op}
}

// ClassifyFile 判定单个文件条目：跳过 / 冲突 / 可执行步骤。
//
// 分支顺序是契约的一部分，不得调整：
//  1. 本地未知优先于一切（否则会在读不到本地时误判成 missing-local 或写入）
//  2. delete 分支独立，且不检查 AfterTruncated（删除不写内容）
//  3. AfterTruncated 在 create/modify 之前统一拦截
//  4. create 分支同时覆盖「ChangeType==create」与「BeforeExisted==false」
//  5. modify 分支内，先比目标态（已经落地）再比截断基线，最后比基线
func ClassifyFile(file FileEntry, local LocalState) Verdict {
	if local.Unknown {
		return conflict(ReasonProbeUnknown)
	}

	if file.ChangeType == "delete" {
		if !local.Exists {
			return skip(SkipAlreadyAbsent)
		}
		if file.BeforeTruncated {
			return conflict(ReasonTruncatedBaseline)
		}
		// BeforeContent 为 nil 时无从比对：按可删处理，与 JS 版一致。
		if file.BeforeContent != nil && !contentEqual(local.Content, file.BeforeContent) {
			return conflict(ReasonContentDrift)
		}
		return step(OpDelete)
	}

	if file.AfterTruncated {
		return conflict(ReasonTruncatedTarget)
	}

	if file.ChangeType == "create" || !file.BeforeExisted {
		if !local.Exists {
			return step(OpWrite)
		}
		// 本批次自己刚创建的文件被再次修改：继续写，不算占用冲突。
		if local.CreatedInBatch {
			if file.AfterContent != nil && contentEqual(local.Content, file.AfterContent) {
				return skip(SkipAlreadyApplied)
			}
			return step(OpWrite)
		}
		if file.AfterContent != nil && contentEqual(local.Content, file.AfterContent) {
			return skip(SkipAlreadyApplied)
		}
		return conflict(ReasonLocalOccupied)
	}

	if !local.Exists {
		// 交付过却不见了：用户删了它，不能悄悄复活。
		// 从未交付过：这是同步到一个还没同步过的目录，写下去不覆盖任何本地内容。
		if !local.Delivered {
			return step(OpWrite)
		}
		return conflict(ReasonMissingLocal)
	}

	// 目标内容已经落地：重叠窗口会重复交付同一条变更，先比目标态再比基线。
	if file.AfterContent != nil && contentEqual(local.Content, file.AfterContent) {
		return skip(SkipAlreadyApplied)
	}
	if file.BeforeTruncated {
		return conflict(ReasonTruncatedBaseline)
	}
	if file.BeforeContent == nil || contentEqual(local.Content, file.BeforeContent) {
		return step(OpWrite)
	}
	return conflict(ReasonContentDrift)
}

// contentEqual 比较两个「可能为 nil 的字符串内容」。
// nil 与空串是不同的事实：nil 表示"没有内容/未提供"，空串表示"文件为空"。
func contentEqual(left, right *string) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

// IsBinaryContent 判断内容是否含 NUL。
//
// 服务端把文件内容当 UTF-8 文本存放，二进制文件里的非法字节会被替换成 U+FFFD，
// 原字节回不来。判据只认 NUL：JSON 能合法承载 \u0000，而真实文本文件几乎不含它。
// U+FFFD 不能作为依据——合法文本本来就可能包含它。
func IsBinaryContent(content *string) bool {
	if content == nil {
		return false
	}
	for _, r := range *content {
		if r == 0 {
			return true
		}
	}
	return false
}
