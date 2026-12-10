package sync

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/dirlock"
)

// ErrSyncBusy 表示同一 workspace 或其目标目录仍有活动同步任务。
var ErrSyncBusy = errors.New("同步正在进行中")

// ErrSyncTimedOut 表示等待云端响应超过 Timeout；旧连接 Detach 且旧处理退出前保持 busy。
var ErrSyncTimedOut = errors.New("同步响应超时")

// ErrSyncDetached 表示同步过程中设备连接已断开。
var ErrSyncDetached = errors.New("设备连接已断开")

// ErrSyncNotConnected 表示发送同步请求时设备尚未连接或已断开。
var ErrSyncNotConnected = errors.New("设备连接已断开，无法拉取")

// ErrNoBindings 表示本机尚未绑定任何 workspace 目录，无法同步。
var ErrNoBindings = errors.New("尚未绑定本地目录，无法同步")

type timer interface {
	Stop() bool
}

// syncTask 的所有字段都受 Client.mu 保护。done 只在活动所有权真正释放时关闭。
type syncTask struct {
	id              uint64
	workspaceID     string
	source          string
	page            int
	files           int
	cursor          int64
	appliedFiles    int
	dirKey          string
	rerun           bool
	awaiting        bool
	hasPendingBatch bool
	timedOut        bool
	failed          bool
	detached        bool
	detachPending   bool
	processing      int
	deadline        timer
	done            chan struct{}
	doneOnce        sync.Once
}

func (t *syncTask) finish() {
	t.doneOnce.Do(func() { close(t.done) })
}

func (t *syncTask) isActive() bool {
	return !t.failed && !t.detached && !t.timedOut
}

func (c *Client) activeTaskLocked(workspaceID string, operationID uint64) (*syncTask, bool) {
	task := c.tasks[workspaceID]
	return task, task != nil && task.id == operationID && task.isActive()
}

func (c *Client) operationInactiveErrLocked(task *syncTask, workspaceID string) error {
	if task != nil {
		switch {
		case task.detached:
			return &LifecycleError{Kind: ErrorDetach, Err: ErrSyncDetached}
		case task.timedOut:
			return &LifecycleError{Kind: ErrorTimeout, Err: ErrSyncTimedOut}
		}
	}
	return fmt.Errorf("workspace %s: %w", workspaceID, ErrSyncBusy)
}

func (c *Client) checkOperationActive(workspaceID string, operationID uint64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	task, active := c.activeTaskLocked(workspaceID, operationID)
	if active {
		return nil
	}
	if task != nil && task.id != operationID {
		return fmt.Errorf("workspace %s: %w", workspaceID, ErrSyncBusy)
	}
	return c.operationInactiveErrLocked(task, workspaceID)
}

var nextOperationID atomic.Uint64

func (c *Client) newTaskLocked(workspaceID, source string) *syncTask {
	// ID 跨 runtime/连接单调递增，旧 Client 的迟到事件不能与新 Client 冲突。
	task := &syncTask{id: nextOperationID.Add(1), workspaceID: workspaceID, source: source, done: make(chan struct{})}
	c.tasks[workspaceID] = task
	return task
}

func (c *Client) startTask(workspaceID, source string) (*syncTask, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.tasks[workspaceID] != nil {
		return nil, fmt.Errorf("workspace %s: %w", workspaceID, ErrSyncBusy)
	}
	return c.newTaskLocked(workspaceID, source), nil
}

func (c *Client) taskFor(workspaceID string) *syncTask {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tasks[workspaceID]
}

func (c *Client) ensureInboundTask(workspaceID string) (*syncTask, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if task := c.tasks[workspaceID]; task != nil {
		if !task.isActive() {
			return task, c.operationInactiveErrLocked(task, workspaceID)
		}
		return task, nil
	}
	return c.newTaskLocked(workspaceID, "batch"), nil
}

// WaitIdle 等待活动所有权释放；timeout 后须由旧连接 Detach 配合收尾。
func (c *Client) WaitIdle(ctx context.Context, workspaceID string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	c.mu.Lock()
	tasks := make([]*syncTask, 0, len(c.tasks))
	for id, task := range c.tasks {
		if workspaceID == "" || id == workspaceID {
			tasks = append(tasks, task)
		}
	}
	c.mu.Unlock()
	for _, task := range tasks {
		select {
		case <-task.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (c *Client) beginOperation(workspaceID string, operationID uint64) {
	c.mu.Lock()
	if task := c.tasks[workspaceID]; task != nil && task.id == operationID {
		task.processing++
	}
	c.mu.Unlock()
}

func (c *Client) eventFor(task *syncTask, phase LifecyclePhase) LifecycleEvent {
	return LifecycleEvent{OperationID: task.id, WorkspaceID: task.workspaceID, Phase: phase,
		Source: task.source, Page: task.page, Files: task.files, AppliedFiles: task.appliedFiles, Cursor: task.cursor}
}

func (c *Client) detachEventIfReadyLocked(task *syncTask) LifecycleEvent {
	if task.detached && task.detachPending && task.processing == 0 {
		task.detachPending = false
		event := c.eventFor(task, PhaseDetached)
		event.Error = &LifecycleError{Kind: ErrorDetach, Err: ErrSyncDetached}
		return event
	}
	return LifecycleEvent{}
}

func (c *Client) failOperation(workspaceID string, operationID uint64, err error) {
	if err == nil {
		return
	}
	c.mu.Lock()
	task := c.tasks[workspaceID]
	if task == nil || task.id != operationID || task.failed || task.detached {
		c.mu.Unlock()
		return
	}
	task.failed = true
	event := c.eventFor(task, PhaseFailed)
	event.Error = err
	c.releaseTaskLocked(task)
	detachEvent := c.detachEventIfReadyLocked(task)
	c.mu.Unlock()
	c.emit(event)
	if detachEvent.Phase != "" {
		c.emit(detachEvent)
	}
}

// finishOperation 只递减所属 operation 的在途处理计数。即使 Detach 已发生，
// 迟到返回也不能删除或释放另一个 operation 的槽位。
func (c *Client) finishOperation(workspaceID string, operationID uint64) {
	c.mu.Lock()
	task := c.tasks[workspaceID]
	if task == nil || task.id != operationID {
		c.mu.Unlock()
		return
	}
	if task.processing > 0 {
		task.processing--
	}
	detachEvent := c.detachEventIfReadyLocked(task)
	c.releaseTaskLocked(task)
	c.mu.Unlock()
	if detachEvent.Phase != "" {
		c.emit(detachEvent)
	}
}

// releaseTaskLocked 只由当前所有者路径调用；完成成功可立即释放，失败或 Detach
// 必须等该 operation 的所有在途处理退出。
func (c *Client) releaseTaskLocked(task *syncTask) {
	if task.processing > 0 {
		return
	}
	if !task.failed && !task.detached {
		return
	}
	delete(c.tasks, task.workspaceID)
	if task.dirKey != "" && c.activeDirs[task.dirKey] == task.id {
		delete(c.activeDirs, task.dirKey)
	}
	if task.deadline != nil {
		task.deadline.Stop()
	}
	task.finish()
}

func (c *Client) expireTask(workspaceID string, operationID uint64) {
	c.mu.Lock()
	task, active := c.activeTaskLocked(workspaceID, operationID)
	if !active {
		c.mu.Unlock()
		return
	}
	// 批次已开始但仍在等待分片时，响应 deadline 继续有效。
	if !task.awaiting && !task.hasPendingBatch {
		c.mu.Unlock()
		return
	}
	task.timedOut = true
	timeoutEvent := c.eventFor(task, PhaseTimedOut)
	timeoutEvent.Error = &LifecycleError{Kind: ErrorTimeout, Err: ErrSyncTimedOut}
	failedEvent := c.eventFor(task, PhaseFailed)
	failedEvent.Error = timeoutEvent.Error
	c.mu.Unlock()
	c.emit(timeoutEvent)
	c.emit(failedEvent)
}

func (c *Client) completePage(workspaceID string, operationID uint64, files, appliedFiles int, cursor int64, hasMore bool) (bool, uint64) {
	c.mu.Lock()
	task, active := c.activeTaskLocked(workspaceID, operationID)
	if !active {
		c.mu.Unlock()
		return false, operationID
	}
	task.files += files
	task.appliedFiles += appliedFiles
	task.cursor = cursor
	task.awaiting = false
	task.hasPendingBatch = false
	c.stopDeadlineLocked(task)
	if hasMore || task.rerun {
		task.rerun = false
		c.mu.Unlock()
		return true, task.id
	}
	delete(c.tasks, workspaceID)
	if task.dirKey != "" && c.activeDirs[task.dirKey] == task.id {
		delete(c.activeDirs, task.dirKey)
	}
	task.finish()
	event := c.eventFor(task, PhaseCompleted)
	c.mu.Unlock()
	c.emit(event)
	return false, task.id
}

func (c *Client) detachTasks() []LifecycleEvent {
	c.mu.Lock()
	tasks := make([]*syncTask, 0, len(c.tasks))
	for _, task := range c.tasks {
		tasks = append(tasks, task)
	}
	events := make([]LifecycleEvent, 0, len(tasks)*2)
	for _, task := range tasks {
		task.detached = true
		c.stopDeadlineLocked(task)
		event := c.eventFor(task, PhaseDetached)
		event.Error = &LifecycleError{Kind: ErrorDetach, Err: ErrSyncDetached}
		if !task.failed && !task.timedOut {
			event.Phase = PhaseFailed
			events = append(events, event)
		}
		if task.processing > 0 {
			task.detachPending = true
		} else {
			event.Phase = PhaseDetached
			events = append(events, event)
		}
		c.releaseTaskLocked(task)
	}
	c.mu.Unlock()
	return events
}

func (c *Client) stopDeadlineLocked(task *syncTask) {
	if task.deadline != nil {
		task.deadline.Stop()
		task.deadline = nil
	}
}

func (c *Client) armDeadline(workspaceID string, operationID uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	task, active := c.activeTaskLocked(workspaceID, operationID)
	if !active {
		return
	}
	c.stopDeadlineLocked(task)
	timeout := c.ResponseTimeout
	if timeout <= 0 {
		timeout = Timeout
	}
	task.deadline = c.afterFunc(timeout, func() { c.expireTask(workspaceID, operationID) })
}

// PullAll 先原子预留全部 workspace 的触发权，任一 busy 时不启动任何一项。
func (c *Client) PullAll(ctx context.Context) error {
	if len(c.Bindings) == 0 {
		return ErrNoBindings
	}
	reserved := make([]*syncTask, 0, len(c.Bindings))
	c.mu.Lock()
	for _, binding := range c.Bindings {
		workspaceID := fmt.Sprint(binding.ProjectID)
		dirKey, err := dirlock.Canonicalize(binding.LocalPath)
		var conflict error
		switch {
		case err != nil:
			conflict = err
		case c.tasks[workspaceID] != nil:
			conflict = ErrSyncBusy
		default:
			if owner, busy := c.activeDirs[dirKey]; busy {
				conflict = fmt.Errorf("目录已被 operation %d 占用: %w", owner, ErrSyncBusy)
			}
		}
		if conflict != nil {
			c.mu.Unlock()
			for _, task := range reserved {
				c.cancelReservation(task)
			}
			return fmt.Errorf("workspace %s: %w", workspaceID, conflict)
		}
		task := c.newTaskLocked(workspaceID, "manual")
		task.dirKey = dirKey
		c.activeDirs[dirKey] = task.id
		reserved = append(reserved, task)
	}
	c.mu.Unlock()
	for idx, task := range reserved {
		if err := c.pullReserved(ctx, task); err != nil {
			for _, unstarted := range reserved[idx+1:] {
				c.cancelReservation(unstarted)
			}
			return err
		}
	}
	return nil
}

func (c *Client) cancelReservation(task *syncTask) {
	c.mu.Lock()
	if current := c.tasks[task.workspaceID]; current == task && !task.awaiting && task.processing == 0 {
		delete(c.tasks, task.workspaceID)
		if task.dirKey != "" && c.activeDirs[task.dirKey] == task.id {
			delete(c.activeDirs, task.dirKey)
		}
		task.finish()
	}
	c.mu.Unlock()
}
