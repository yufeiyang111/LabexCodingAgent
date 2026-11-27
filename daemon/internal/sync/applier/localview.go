// localview.go 维护同步过程中的虚拟本地视图。
//
// 探针给的是"同步开始前"的状态，而同一批次里同一路径可能被多次修改。
// 每产出一个步骤就把结果写回视图，后一步才能拿到正确的"基"。
//
// 视图维护**两份**状态：
//
//	overlay  —— 当前状态，随每次 RecordApplied 更新，用于判定"下一步的基"
//	baseline —— **当前 change-set 开始时**的状态，用于 journal 回退记录
//
// 为什么 baseline 按 change-set 而不是按批次重置：
// journal 每条记录对应一条可独立回退的变更。若两个 change-set 都改了同一文件，
// 第二条的 journal 必须记"这个 change-set 之前的内容"（即第一条的结果），
// 否则「回退最后 1 步」会把文件退到批次开始前，而不是退一步。
//
// 这个错误在 S2 期间真实存在过：批次级 baseline 让两条 journal 都记 ORIGINAL，
// 回退 1 步直接退到最初版本，跳过了中间状态。
package applier

import "github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/journal"

// localView 维护同步过程中的虚拟本地视图。
type localView struct {
	applier *Applier
	// overlay 是"当前状态"：随每次 RecordApplied 更新。
	overlay map[string]LocalState
	// baseline 是"当前 change-set 开始时"的状态。
	// 每个 change-set 开始前由 ResetBaseline 清空，随后按需重新读取。
	baseline map[string]LocalState
	created  map[string]struct{}
	// delivered 是这个目录收到过哪些路径（journal 里有记录）。
	delivered map[string]struct{}
}

func newLocalView(applier *Applier, j *journal.Journal) *localView {
	return &localView{
		applier:   applier,
		overlay:   make(map[string]LocalState),
		baseline:  make(map[string]LocalState),
		created:   make(map[string]struct{}),
		delivered: j.Paths(),
	}
}

// ResetBaseline 在每个 change-set 开始前调用，让 baseline 反映"这个集合开始前"的状态。
func (v *localView) ResetBaseline() {
	v.baseline = make(map[string]LocalState)
}

// Get 返回路径的当前状态。
//
// 三态语义：exists=true 且可读；exists=false 确认不存在；err != nil 表示无法判断。
// 「不存在」与「读不到」必须分开——折叠成一个信号会让权限问题变成
// 静默的 missing-local 冲突。
func (v *localView) Get(path string) (LocalState, error) {
	state, ok := v.overlay[path]
	if !ok {
		content, exists, err := v.applier.Read(path)
		if err != nil {
			return LocalState{}, err
		}
		state = LocalState{Exists: exists}
		if exists {
			text := string(content)
			state.Content = &text
		}
	}
	// 本 change-set 内首次触达该路径时记录基线；同一集合内后续变更不覆盖。
	if _, recorded := v.baseline[path]; !recorded {
		v.baseline[path] = state
	}
	return state, nil
}

// Baseline 返回路径在当前 change-set 开始前的状态。
// 未读取过的路径返回零值（不存在）。
func (v *localView) Baseline(path string) LocalState {
	return v.baseline[path]
}

// RecordApplied 把写入结果写回视图。
func (v *localView) RecordApplied(step plannedStep) {
	state := LocalState{Exists: step.op != "delete"}
	if step.op != "delete" {
		content := string(step.content)
		state.Content = &content
	}
	v.overlay[step.path] = state
	v.delivered[step.path] = struct{}{}
	if step.op == "delete" {
		delete(v.created, step.path)
	}
}
