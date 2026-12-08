package sync

import "errors"

// LifecyclePhase 是 sync.Client 已实际执行到的同步阶段。
type LifecyclePhase string

const (
	PhaseNotifyReceived   LifecyclePhase = "notify_received"
	PhaseNotifyDeferred   LifecyclePhase = "notify_deferred"
	PhasePullSent         LifecyclePhase = "pull_sent"
	PhaseBatchStarted     LifecyclePhase = "batch_started"
	PhaseChunkReceived    LifecyclePhase = "chunk_received"
	PhaseBatchComplete    LifecyclePhase = "batch_complete"
	PhaseApplying         LifecyclePhase = "applying"
	PhasePageApplied      LifecyclePhase = "page_applied"
	PhaseJournalCommitted LifecyclePhase = "journal_committed"
	PhaseCompleted        LifecyclePhase = "completed"
	PhaseFailed           LifecyclePhase = "failed"
	PhaseTimedOut         LifecyclePhase = "timed_out"
	PhaseDetached         LifecyclePhase = "detached"
)

// LifecycleErrorKind 是供投影分类使用的稳定错误类别，不暴露原始 WSS payload。
type LifecycleErrorKind string

const (
	ErrorChecksum  LifecycleErrorKind = "checksum"
	ErrorApply     LifecycleErrorKind = "apply"
	ErrorJournal   LifecycleErrorKind = "journal"
	ErrorTransport LifecycleErrorKind = "transport"
	ErrorTimeout   LifecycleErrorKind = "timeout"
	ErrorDetach    LifecycleErrorKind = "detach"
)

// LifecycleError 是 Client 在执行路径上产生的结构化错误。
type LifecycleError struct {
	Kind LifecycleErrorKind
	Err  error
}

func (e *LifecycleError) Error() string { return e.Err.Error() }
func (e *LifecycleError) Unwrap() error { return e.Err }

func wrapLifecycleError(kind LifecycleErrorKind, err error) error {
	if err == nil {
		return nil
	}
	var existing *LifecycleError
	if errors.As(err, &existing) {
		return err
	}
	return &LifecycleError{Kind: kind, Err: err}
}

// LifecycleEvent 只包含 Client 在执行路径上确知的事实，不包含 WSS 原始报文。
type LifecycleEvent struct {
	OperationID uint64
	WorkspaceID string
	Phase       LifecyclePhase
	Source      string
	Page        int
	HasMore     bool
	// Files 是当前页包内文件数；AppliedFiles 是 Engine 实际写盘数。
	Files        int
	AppliedFiles int
	Cursor       int64
	Error        error
}

// LifecycleObserver 接收同步权威事件；实现方只能消费和投影事件。
type LifecycleObserver interface {
	OnSyncEvent(LifecycleEvent)
}

func (c *Client) emit(event LifecycleEvent) {
	if c.Observer != nil {
		c.Observer.OnSyncEvent(event)
	}
}

func (c *Client) emitOperation(workspaceID string, operationID uint64, phase LifecyclePhase) {
	c.emitOperationSnapshot(workspaceID, operationID, phase, nil)
}

// emitOperationSnapshot 在 Client.mu 锁下构造任务事件快照再解锁回调，避免并发读 syncTask 字段。
func (c *Client) emitOperationSnapshot(workspaceID string, operationID uint64, phase LifecyclePhase, adjust func(*LifecycleEvent)) {
	c.mu.Lock()
	task := c.tasks[workspaceID]
	if task == nil || task.id != operationID {
		c.mu.Unlock()
		return
	}
	event := c.eventFor(task, phase)
	if adjust != nil {
		adjust(&event)
	}
	c.mu.Unlock()
	c.emit(event)
}
