// packagewire.go 解析云端 sync.batch 的线格式。
//
// 字段名是 camelCase：包内容由后端的 SyncBatchPackage record 序列化而来，
// 那份格式在 S3 就已被两端验证过。信封（workspace_id / batch_id / package_hash）
// 是 snake_case，两者在协议文档里分别标注——强行统一会同时打断
// 已通过的解析路径。
package sync

import (
	"encoding/json"
	"fmt"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/applier"
)

// WirePackage 是一次 sync.batch 的完整内容。
type WirePackage struct {
	WorkspaceID    string          `json:"workspaceId"`
	ProjectID      int             `json:"projectId"`
	AfterCursor    int64           `json:"afterChangeSetId"`
	RawChangeSets  []WireChangeSet `json:"changeSets"`
	RawChangedFile []WireFileEntry `json:"changedFiles"`
	HasMore        bool            `json:"hasMore"`
	HasMoreTail    bool            `json:"hasMoreChangedFiles"`
}

// WireChangeSet 是一个 change-set 及其全部文件。
type WireChangeSet struct {
	ChangeSetID int64           `json:"changeSetId"`
	TaskID      *int64          `json:"taskId"`
	Status      string          `json:"status"`
	UpdateTime  string          `json:"updateTime"`
	Files       []WireFileEntry `json:"files"`
}

// WireFileEntry 是单个文件变更。
//
// 内容字段用 *string 而不是 string：nil 表示"没有内容"（删除、或服务端未提供），
// 空串表示"文件内容为空"。两者在判定里是不同的事实（verdict.go）。
type WireFileEntry struct {
	ChangeID        string  `json:"changeId"`
	ChangeSetID     int64   `json:"changeSetId"`
	RelativePath    string  `json:"relativePath"`
	ChangeType      string  `json:"changeType"`
	Status          string  `json:"status"`
	BeforeExisted   bool    `json:"beforeExisted"`
	AfterExisted    bool    `json:"afterExisted"`
	BeforeTruncated bool    `json:"beforeTruncated"`
	AfterTruncated  bool    `json:"afterTruncated"`
	BeforeContent   *string `json:"beforeContent"`
	AfterContent    *string `json:"afterContent"`
	UpdateTime      string  `json:"updateTime"`
}

// ParsePackage 解析载荷字节。
//
// 空的 changeSets 与 changedFiles 是合法结果（本次没有新变更），不是错误：
// 服务端在"游标已追平"时就会返回这种包，把它当失败会让 daemon
// 每次追平后都报一次错。
func ParsePackage(payload []byte) (WirePackage, error) {
	var pkg WirePackage
	if err := json.Unmarshal(payload, &pkg); err != nil {
		return WirePackage{}, fmt.Errorf("parse sync package: %w", err)
	}
	return pkg, nil
}

// ChangeSets 把线格式转成应用层的 change-set 列表。
func (p WirePackage) ChangeSets() []applier.ChangeSet {
	sets := make([]applier.ChangeSet, 0, len(p.RawChangeSets))
	for _, wire := range p.RawChangeSets {
		files := make([]applier.ChangeFile, 0, len(wire.Files))
		for _, entry := range wire.Files {
			files = append(files, entry.toChangeFile())
		}
		sets = append(sets, applier.ChangeSet{ChangeSetID: wire.ChangeSetID, Files: files})
	}
	return sets
}

// TailFiles 把"游标之内、状态或内容变化过"的文件转成变更列表。
//
// 它们不是新的 change-set：对应的集合早已应用，游标不动。
// 但内容与状态可能要更新（文件被追加、被 undo/apply/reject 改了状态），
// 所以必须单独走一次应用（见 ApplyTail）。
func (p WirePackage) TailFiles() []applier.ChangeFile {
	files := make([]applier.ChangeFile, 0, len(p.RawChangedFile))
	for _, entry := range p.RawChangedFile {
		files = append(files, entry.toChangeFile())
	}
	return files
}

func (e WireFileEntry) toChangeFile() applier.ChangeFile {
	return applier.ChangeFile{
		ChangeID:        e.ChangeID,
		ChangeSetID:     e.ChangeSetID,
		Path:            e.RelativePath,
		ChangeType:      e.ChangeType,
		Status:          e.Status,
		BeforeContent:   e.BeforeContent,
		AfterContent:    e.AfterContent,
		BeforeExisted:   e.BeforeExisted,
		BeforeTruncated: e.BeforeTruncated,
		AfterTruncated:  e.AfterTruncated,
	}
}

// FileCount 是包内文件总数，用于进度与"空包"判定。
func (p WirePackage) FileCount() int {
	total := len(p.RawChangedFile)
	for _, set := range p.RawChangeSets {
		total += len(set.Files)
	}
	return total
}

// MaxChangeSetID 是包内最大的 change-set id；空包返回 0。
func (p WirePackage) MaxChangeSetID() int64 {
	var max int64
	for _, set := range p.RawChangeSets {
		if set.ChangeSetID > max {
			max = set.ChangeSetID
		}
	}
	return max
}
