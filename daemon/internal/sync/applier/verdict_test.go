package applier

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// 向量的权威来源是仓库根的 shared/sync-verdict-vectors.json，
// 与 JS 侧 syncVerdictVectors.test.mjs 读的是同一份文件。
// 这样任何一侧的判定顺序变化都会被另一侧的 CI 抓到。
const vectorsRelative = "../../../../shared/sync-verdict-vectors.json"

// vectorFile / vectorLocal 用 present* 类型，以区分「缺省」与「显式 null」。
// 用 *string 时两者都是 nil，向量里写 null 的条目会被静默套上 defaults。
type vectorFile struct {
	ChangeType      string        `json:"changeType"`
	BeforeExisted   presentBool   `json:"beforeExisted"`
	BeforeContent   presentString `json:"beforeContent"`
	AfterContent    presentString `json:"afterContent"`
	BeforeTruncated bool          `json:"beforeTruncated"`
	AfterTruncated  bool          `json:"afterTruncated"`
}

type vectorLocal struct {
	Exists         presentBool   `json:"exists"`
	Content        presentString `json:"content"`
	Unknown        bool          `json:"unknown"`
	CreatedInBatch bool          `json:"createdInBatch"`
	Delivered      presentBool   `json:"delivered"`
}

type vectorExpect struct {
	Kind   string `json:"kind"`
	Reason string `json:"reason"`
	Op     string `json:"op"`
}

type vector struct {
	Name   string       `json:"name"`
	Desc   string       `json:"desc"`
	File   vectorFile   `json:"file"`
	Local  vectorLocal  `json:"local"`
	Expect vectorExpect `json:"expect"`
}

type vectorPayload struct {
	Defaults struct {
		File  vectorFile  `json:"file"`
		Local vectorLocal `json:"local"`
	} `json:"defaults"`
	Vectors []vector `json:"vectors"`
}

// resolveString：覆盖优先，其次 defaults，都没有则 nil。
func resolveString(override, defaults presentString) *string {
	if override.Set {
		return override.Value
	}
	return defaults.Value
}

// resolveBool：覆盖优先，其次 defaults，都没有则 fallback。
// 注意显式 null 与缺省在布尔语义上同样落到 fallback，
// 但 exists=null 的用例由 presentBool.Set 保留，交给调用方判断（见 mergeLocal）。
func resolveBool(override, defaults presentBool, fallback bool) bool {
	if override.Set && override.Value != nil {
		return *override.Value
	}
	if !override.Set && defaults.Value != nil {
		return *defaults.Value
	}
	return fallback
}

func loadVectors(t *testing.T) ([]vector, vectorFile, vectorLocal) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(vectorsRelative))
	if err != nil {
		t.Fatalf("读取共享向量失败（%s）：%v", vectorsRelative, err)
	}
	var payload vectorPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("解析共享向量失败：%v", err)
	}
	if len(payload.Vectors) == 0 {
		t.Fatal("共享向量为空")
	}
	return payload.Vectors, payload.Defaults.File, payload.Defaults.Local
}

func mergeFile(defaults, override vectorFile) FileEntry {
	return FileEntry{
		ChangeType:      firstNonEmpty(override.ChangeType, defaults.ChangeType),
		BeforeExisted:   resolveBool(override.BeforeExisted, defaults.BeforeExisted, true),
		BeforeContent:   resolveString(override.BeforeContent, defaults.BeforeContent),
		AfterContent:    resolveString(override.AfterContent, defaults.AfterContent),
		BeforeTruncated: override.BeforeTruncated || defaults.BeforeTruncated,
		AfterTruncated:  override.AfterTruncated || defaults.AfterTruncated,
	}
}

func mergeLocal(defaults, override vectorLocal) LocalState {
	// exists=null 不是"不存在"，而是"不知道"——归一层会把它转成 Unknown=true。
	// 向量 local-exists-null-not-unknown 固定的正是「判定层不做这个转换」：
	// 若在这里擅自当成 Unknown，Go 就会与 JS 不一致（JS 得到 missing-local）。
	// JS 侧 `{ ...defaults.local, ...{ exists: null } }` 得到 exists===null，
	// 在 classifyFile 里按 falsy 走 !local.exists 分支，等价于 Exists=false。
	var exists bool
	switch {
	case override.Exists.Set && override.Exists.Value != nil:
		exists = *override.Exists.Value
	case override.Exists.Set:
		exists = false // 显式 null：falsy，与 JS 一致
	case defaults.Exists.Value != nil:
		exists = *defaults.Exists.Value
	default:
		exists = true
	}
	return LocalState{
		Exists:         exists,
		Content:        resolveString(override.Content, defaults.Content),
		Unknown:        override.Unknown || defaults.Unknown,
		CreatedInBatch: override.CreatedInBatch || defaults.CreatedInBatch,
		Delivered:      resolveBool(override.Delivered, defaults.Delivered, true),
	}
}

func firstNonEmpty(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}

// TestVerdictVectors 跑完整向量表。
func TestVerdictVectors(t *testing.T) {
	vectors, fileDefaults, localDefaults := loadVectors(t)
	for _, item := range vectors {
		t.Run(item.Name, func(t *testing.T) {
			file := mergeFile(fileDefaults, item.File)
			local := mergeLocal(localDefaults, item.Local)
			got := ClassifyFile(file, local)

			if string(got.Kind) != item.Expect.Kind {
				t.Fatalf("%s\nfile=%+v\nlocal=%+v\nkind=%s，期望 %s",
					item.Desc, describeFile(file), describeLocal(local), got.Kind, item.Expect.Kind)
			}
			switch got.Kind {
			case KindConflict, KindSkip:
				if got.Reason != item.Expect.Reason {
					t.Fatalf("%s：reason=%s，期望 %s", item.Desc, got.Reason, item.Expect.Reason)
				}
			case KindStep:
				if string(got.Op) != item.Expect.Op {
					t.Fatalf("%s：op=%s，期望 %s", item.Desc, got.Op, item.Expect.Op)
				}
			}
		})
	}
}

func describeFile(f FileEntry) string {
	return "type=" + f.ChangeType +
		" beforeExisted=" + boolText(f.BeforeExisted) +
		" before=" + stringText(f.BeforeContent) +
		" after=" + stringText(f.AfterContent) +
		" beforeTrunc=" + boolText(f.BeforeTruncated) +
		" afterTrunc=" + boolText(f.AfterTruncated)
}

func describeLocal(l LocalState) string {
	return "exists=" + boolText(l.Exists) +
		" content=" + stringText(l.Content) +
		" unknown=" + boolText(l.Unknown) +
		" createdInBatch=" + boolText(l.CreatedInBatch) +
		" delivered=" + boolText(l.Delivered)
}

func boolText(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

func stringText(v *string) string {
	if v == nil {
		return "null"
	}
	return `"` + *v + `"`
}

// TestVerdictCoversAllReasons 确认向量表覆盖了全部六类冲突原因。
// 少覆盖一类，就等于那一类在两个实现之间没有契约约束。
func TestVerdictCoversAllReasons(t *testing.T) {
	vectors, _, _ := loadVectors(t)
	seen := make(map[string]bool)
	for _, item := range vectors {
		if item.Expect.Kind == string(KindConflict) {
			seen[item.Expect.Reason] = true
		}
	}
	for _, reason := range []ConflictReason{
		ReasonMissingLocal, ReasonContentDrift, ReasonLocalOccupied,
		ReasonTruncatedBaseline, ReasonTruncatedTarget, ReasonProbeUnknown,
	} {
		if !seen[string(reason)] {
			t.Errorf("向量表缺少冲突原因：%s", reason)
		}
	}
}

func TestIsBinaryContent(t *testing.T) {
	nul := "abc\x00def"
	text := "中文内容\n正常文本"
	empty := ""

	if !IsBinaryContent(&nul) {
		t.Error("含 NUL 应判为二进制")
	}
	if IsBinaryContent(&text) {
		t.Error("普通文本不应判为二进制")
	}
	if IsBinaryContent(&empty) {
		t.Error("空内容不应判为二进制")
	}
	if IsBinaryContent(nil) {
		t.Error("nil 内容不应判为二进制")
	}
}
