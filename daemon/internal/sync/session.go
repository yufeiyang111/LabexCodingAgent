// session.go 把一个云端包落到本机目录，并维护游标与 journal。
//
// 这一层不碰网络：输入是已重组、已通过整包哈希校验的字节，输出是"写了多少、
// 冲突多少、游标到哪、各段花了多久"。网络与消息编排在 client.go，两者分开是因为
// 应用逻辑必须能在没有连接的情况下被测试（S2 的 117 项测试就是这样跑起来的）。
package sync

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/applier"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/journal"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/transport"
)

// Workspace 是一个已绑定到本机目录的同步目标。
//
// 一个 workspace 对应一个 project，对应一个本地目录，对应一份 journal。
// 三者一起构成"这个项目在本机的同步状态"——拆开保存会出现
// "有游标但没有回退依据"这种无法处理的中间态。
type Workspace struct {
	ProjectID int
	Root      string
	Journal   *journal.Journal
	Store     *journal.JournalStore
	// Policy 是冲突策略：strict | skip | overwrite（FR-C-02）。
	Policy string
}

// TailCursor 是尾巴扫描的续拉点（B1 的第二条进度线）。
type TailCursor struct {
	UpdateTime string
	ChangeID   string
}

// PhaseTimings 是 FR-P-01 要求的四段耗时。
//
// 分开记是因为四段的瓶颈各不相同：pulling 看网络与通道，verifying 是 CPU + 读，
// applying 是 fsync 等待，journal 是整文件重写。合成一个数字就看不出
// 该优化哪一段——而 S0 的结论（写盘 64% 耗在 close() 的刷盘上）正是靠这种拆分得到的。
type PhaseTimings struct {
	// Pulling 从发出 sync.pull 到载荷字节就绪（含分片重组 / HTTP 下载）。
	Pulling time.Duration
	// Verifying 判定：读本地 + verdict，按 change-set 串行。
	Verifying time.Duration
	// Applying 写盘：分片并行落盘。
	Applying time.Duration
	// Journal 裁剪 + 整文件落盘（含游标与尾巴续拉点）。
	Journal time.Duration
}

// Sum 是四段之和。与总耗时的差额就是解析 JSON 等未归类的开销。
func (t PhaseTimings) Sum() time.Duration {
	return t.Pulling + t.Verifying + t.Applying + t.Journal
}

// ApplyOutcome 是一次包应用的结果。
type ApplyOutcome struct {
	// Applied 实际写盘的文件数（合并后）。
	Applied int
	// Conflicts 冲突列表。
	Conflicts []applier.Conflict
	// Skipped 跳过列表。
	Skipped []applier.Skip
	// Failures 写盘失败。
	Failures []applier.ApplyFailure
	// Cursor 应用后应上报的游标。
	Cursor int64
	// ChangeSets 本次应用的 change-set 数量。
	ChangeSets int
	// TailFiles 本次处理的尾巴文件数量。
	TailFiles int
	// FileCount 包内文件总数（进度分母）。
	FileCount int
	// Timings 写盘侧三段耗时（pulling 由网络层补齐）。
	Timings PhaseTimings
}

// Engine 把包应用到 workspace，并负责 journal 持久化。
type Engine struct {
	Limits    applier.Limits
	Transport transport.TransportLimits
}

// NewEngine 创建引擎，参数为空时用生产默认值。
func NewEngine(limits applier.Limits, tr transport.TransportLimits) *Engine {
	if tr.WSSSingleFrameMaxBytes <= 0 {
		tr = transport.DefaultTransportLimits()
	}
	return &Engine{Limits: limits, Transport: tr}
}

// OpenWorkspace 载入（或初始化）一个 workspace 的 journal。
//
// journal 载入失败**不能**降级成空 journal：那会让游标归零、整批重放，
// 而重放遇到用户改过的文件会变成一片冲突。错误必须上抛，由用户决定。
func (e *Engine) OpenWorkspace(projectID int, root, stateDir, policy string) (*Workspace, error) {
	absolute, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve workspace root %s: %w", root, err)
	}
	if info, statErr := os.Stat(absolute); statErr != nil {
		return nil, fmt.Errorf("workspace root %s: %w", absolute, statErr)
	} else if !info.IsDir() {
		return nil, fmt.Errorf("workspace root %s is not a directory", absolute)
	}
	if policy == "" {
		policy = applier.PolicyStrict
	}
	store := journal.NewJournalStore(journalPath(stateDir, projectID))
	loaded, err := store.Load()
	if err != nil {
		return nil, err
	}
	return &Workspace{
		ProjectID: projectID,
		Root:      absolute,
		Journal:   loaded,
		Store:     store,
		Policy:    policy,
	}, nil
}

// ReadWorkspaceCursor 只读返回工作区已落盘的同步游标；尚未创建 journal 时返回 0。
func ReadWorkspaceCursor(stateDir string, projectID int) (int64, error) {
	if stateDir == "" || projectID <= 0 {
		return 0, nil
	}
	loaded, err := journal.NewJournalStore(journalPath(stateDir, projectID)).Load()
	if err != nil {
		return 0, err
	}
	return loaded.Cursor, nil
}

func journalPath(stateDir string, projectID int) string {
	return filepath.Join(stateDir, "journal", fmt.Sprintf("%d.jsonl", projectID))
}

// ApplyPackage 应用一个完整包，并在无失败时推进尾巴续拉点。
//
// 顺序是 change-set 先、尾巴后：尾巴行描述的是"已应用集合里的文件又被改了"，
// 它必须建立在集合已经落盘的基础上。反过来会让尾巴行读到尚未写入的基态，
// 被判成 content-drift。
//
// 游标、尾巴续拉点与 journal 条目在**同一次**落盘里提交：分两次写会让每页
// 多重写一遍整个 journal 文件（2,000 文件的项目压缩后约 6 MB）。
//
// 任一步失败都不推进游标：游标只表示"到这里为止全部完整"。
// progress 可为 nil；非 nil 时会在处理过程中收到进度事件（可能并发调用）。
func (e *Engine) ApplyPackage(ws *Workspace, pkg WirePackage, tail TailCursor,
	progress func(applier.ProgressEvent)) (ApplyOutcome, error) {
	outcome := ApplyOutcome{
		Cursor:     ws.Journal.Cursor,
		ChangeSets: len(pkg.RawChangeSets),
		TailFiles:  len(pkg.RawChangedFile),
		FileCount:  pkg.FileCount(),
	}
	batchApplier := &applier.BatchApplier{
		Applier:    &applier.Applier{Root: ws.Root, MaxFileBytes: e.Limits.MaxFileBytes},
		Journal:    ws.Journal,
		Limits:     e.Limits,
		Policy:     ws.Policy,
		OnProgress: progress,
	}

	sets := pkg.ChangeSets()
	if len(sets) > 0 {
		result := batchApplier.Apply(sets)
		outcome.Applied += result.Applied
		outcome.Conflicts = append(outcome.Conflicts, result.Conflicts...)
		outcome.Skipped = append(outcome.Skipped, result.Skipped...)
		outcome.Failures = append(outcome.Failures, result.Failures...)
		outcome.Cursor = result.Cursor
		outcome.Timings.Verifying += result.VerifyTime
		outcome.Timings.Applying += result.ApplyTime
	}

	// change-set 阶段有失败时不再处理尾巴：此时本地状态是"部分应用"，
	// 尾巴行基于的基态并不成立，继续写只会扩大不一致。
	if len(outcome.Failures) == 0 && len(pkg.RawChangedFile) > 0 {
		result := batchApplier.ApplyTail(pkg.TailFiles())
		outcome.Applied += result.Applied
		outcome.Conflicts = append(outcome.Conflicts, result.Conflicts...)
		outcome.Skipped = append(outcome.Skipped, result.Skipped...)
		outcome.Failures = append(outcome.Failures, result.Failures...)
		outcome.Timings.Verifying += result.VerifyTime
		outcome.Timings.Applying += result.ApplyTime
	}

	// 尾巴续拉点只在 change-set 阶段**完整**走完时推进。判据是游标追上了包内
	// 最大集合：冲突阻断、写盘失败都会让游标停在中途。推进意味着"这些行都处理过了"，
	// 中途失败时推进会让没写成功的行永久消失——它们下次不会再被服务端返回。
	if len(outcome.Failures) == 0 && outcome.Cursor >= pkg.MaxChangeSetID() && tail.UpdateTime != "" {
		ws.Journal.TailUpdateTime = tail.UpdateTime
		ws.Journal.TailChangeID = tail.ChangeID
	}

	journalStart := time.Now()
	err := e.commit(ws)
	outcome.Timings.Journal = time.Since(journalStart)
	if err != nil {
		return outcome, err
	}
	return outcome, nil
}

// commit 裁剪并持久化 journal。
//
// 先裁剪再落盘：超过上限时丢弃最旧条目只影响最旧的回退能力，
// 而不裁剪会让 journal 无限增长直到磁盘满——后者会让**下一次**同步也失败。
func (e *Engine) commit(ws *Workspace) error {
	limits := e.Limits.Normalize()
	ws.Journal.Trim(limits.MaxJournalEntries, limits.MaxJournalBytes)
	if err := ws.Store.Save(ws.Journal); err != nil {
		// journal 保存失败必须显式失败（NFR-REL-02）：文件已经写盘，
		// 但回退依据没有落盘；报成功会让用户以为可以一键回退。
		return fmt.Errorf("保存同步记录失败，本次不回退也无法回退：%w", err)
	}
	return nil
}

// ReportConflicts 把冲突转成待上报的消息列表。
//
// 上报的是路径与原因码，不含内容：云端不需要知道文件内容（它有云端的版本），
// 而把内容随每条冲突回传会让一次冲突报告变成一次上传。
func (o ApplyOutcome) ReportConflicts() []map[string]string {
	reports := make([]map[string]string, 0, len(o.Conflicts))
	for _, conflict := range o.Conflicts {
		reports = append(reports, map[string]string{
			"path":   conflict.Path,
			"reason": string(conflict.Reason),
		})
	}
	return reports
}

// SkippedReasons 统计跳过原因，供日志与诊断。
func (o ApplyOutcome) SkippedReasons() map[string]int {
	counts := make(map[string]int, 4)
	for _, skip := range o.Skipped {
		counts[skip.Reason]++
	}
	return counts
}
