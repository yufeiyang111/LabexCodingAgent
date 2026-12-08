// client.go 是 daemon 侧的同步编排：收到 sync.notify 后拉取、落盘、回报。
//
// 它不碰 WebSocket：发消息通过 Sender 接口，收消息由 Runner 转进来。
// 这样同步编排可以在没有连接的情况下被测试，也不会让 internal/sync
// 反向依赖 internal/device（后者已经知道了"消息类型"这一层）。
package sync

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/transport"
)

// Sender 是一条能把消息发给云端的连接。
type Sender interface {
	Send(messageType string, payload any) error
}

// Binding 是 workspace → 本地目录的映射，由 daemon 配置提供。
type Binding struct {
	ProjectID int
	LocalPath string
	Policy    string
}

// Client 负责一次同步的完整生命周期。
type Client struct {
	Engine *Engine
	// StateDir 存 journal 与下载临时文件。
	StateDir string
	// Bindings 是已绑定的目录。未绑定的 workspace 收到通知会被显式拒绝，
	// 而不是悄悄挑一个目录写进去。
	Bindings []Binding
	// Downloader 用于 HTTP 通道；DeviceID 必须由调用方填好。
	Downloader *transport.Downloader
	// OnTimings 每页应用完成后调用（FR-P-01），可为 nil。
	OnTimings func(workspaceID string, timings PhaseTimings, total time.Duration, files int)
	// Observer 接收此 Client 真实执行路径产生的唯一生命周期事件流。
	Observer LifecycleObserver
	// ResponseTimeout 为零时使用 Timeout；测试可缩短以驱动同一真实定时器路径。
	ResponseTimeout time.Duration

	mu       sync.Mutex
	sender   Sender
	channels map[string]*wireBatch
	// pullSentAt 记录每个 workspace 的 sync.pull 发出时刻，用来量 pulling 段。
	pullSentAt map[string]time.Time
	// tasks 以 operation ID 记录每个 workspace 的唯一活动任务。
	tasks map[string]*syncTask
	// activeDirs 以 operation ID 记录规范目录所有者，迟到任务不能释放新任务的槽位。
	activeDirs map[string]uint64
	// now/afterFunc 由确定性测试替换，生产使用真实单调时钟。
	now       func() time.Time
	afterFunc func(time.Duration, func()) timer
}

// wireBatch 是一次 sync.batch 信封携带的元信息（不含内容）。
type wireBatch struct {
	workspaceID  string
	batchID      string
	channel      string
	payloadBytes int64
	packageHash  string
	totalChunks  int
	hasMore      bool
	nextCursor   WireCursor
	// reassembler 在收到第一片时才创建：新建一个重组器会分配槽位 map，
	// 而绝大多数批次根本走不到分片通道。
	reassembler *transport.Reassembler
}

// WireCursor 是服务端信封里的续拉游标（snake_case，见 SyncBatchSender）。
type WireCursor struct {
	AfterChangeSetID int64  `json:"after_change_set_id"`
	TailUpdateTime   string `json:"tail_update_time"`
	TailChangeID     string `json:"tail_change_id"`
}

// NewClient 创建客户端。
func NewClient(engine *Engine, stateDir string, bindings []Binding) *Client {
	return &Client{
		Engine:     engine,
		StateDir:   stateDir,
		Bindings:   bindings,
		channels:   map[string]*wireBatch{},
		pullSentAt: map[string]time.Time{},
		tasks:      map[string]*syncTask{},
		activeDirs: map[string]uint64{},
		now:        time.Now,
		afterFunc: func(delay time.Duration, fn func()) timer {
			return time.AfterFunc(delay, fn)
		},
	}
}

// Attach 绑定一条可用连接。重连后必须重新调用：旧连接已失效。
func (c *Client) Attach(sender Sender) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sender = sender
}

// Detach 在连接断开时清空在途批次。
//
// 不清空的话，重连后收到的分片会拼到上一轮的槽位里：total 相同、
// 内容来自不同批次，最后整包哈希失败，而错误指向"内容被改过"。
func (c *Client) Detach() {
	c.mu.Lock()
	c.sender = nil
	c.channels = map[string]*wireBatch{}
	c.pullSentAt = map[string]time.Time{}
	c.mu.Unlock()
	events := c.detachTasks()
	for _, event := range events {
		c.emit(event)
	}
}

// HandleMessage 处理一条云端发来的同步消息。
//
// 返回的错误只用于日志：同步是后台流程，失败时 daemon 仍须保持在线。
func (c *Client) HandleMessage(ctx context.Context, messageType string, payload json.RawMessage) error {
	if ctx == nil {
		ctx = context.Background()
	}
	switch messageType {
	case "sync.notify":
		return c.handleNotify(ctx, payload)
	case "sync.batch", "sync.batch.chunk":
		return c.handleBatchMessage(ctx, messageType, payload)
	default:
		return nil
	}
}

func (c *Client) handleBatchMessage(ctx context.Context, messageType string, payload json.RawMessage) error {
	var envelope struct {
		WorkspaceID string `json:"workspace_id"`
	}
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return fmt.Errorf("decode %s: %w", messageType, err)
	}
	if envelope.WorkspaceID == "" {
		return fmt.Errorf("%s without workspace_id", messageType)
	}
	task, err := c.ensureInboundTask(envelope.WorkspaceID)
	if err != nil {
		return err
	}
	operationID := task.id
	c.mu.Lock()
	task.processing++
	c.mu.Unlock()
	if messageType == "sync.batch" {
		err = c.handleBatch(ctx, payload, operationID)
	} else {
		err = c.handleChunk(ctx, payload, operationID)
	}
	if err != nil {
		c.failOperation(envelope.WorkspaceID, operationID, err)
	}
	c.finishOperation(envelope.WorkspaceID, operationID)
	return err
}

// handleNotify 处理触发通知：先按本地游标发 sync.pull，并透传云端的触发来源。
func (c *Client) handleNotify(ctx context.Context, payload json.RawMessage) error {
	var notify struct {
		WorkspaceID  string `json:"workspace_id"`
		LatestCursor int64  `json:"latest_cursor"`
		Trigger      string `json:"trigger"`
	}
	if err := json.Unmarshal(payload, &notify); err != nil {
		return fmt.Errorf("decode sync.notify: %w", err)
	}
	if notify.WorkspaceID == "" {
		return fmt.Errorf("sync.notify without workspace_id")
	}
	return c.pullWithTrigger(ctx, notify.WorkspaceID, notify.Trigger, "notify")
}

// Pull 按本地游标向云端要下一批。
//
// 游标来自 journal 而不是内存：进程重启后内存是空的，而 journal 记着
// "上次写到哪"。用内存游标会让重启后的第一次同步重放全部历史。
func (c *Client) Pull(ctx context.Context, workspaceID string) error {
	return c.pullWithTrigger(ctx, workspaceID, "", "manual")
}

func (c *Client) pullReserved(ctx context.Context, task *syncTask) error {
	c.mu.Lock()
	current := c.tasks[task.workspaceID]
	c.mu.Unlock()
	if current != task {
		return fmt.Errorf("workspace %s: %w", task.workspaceID, ErrSyncBusy)
	}
	return c.pullWithTrigger(ctx, task.workspaceID, "", "reserved:"+task.source)
}

func (c *Client) pullWithTrigger(_ context.Context, workspaceID, trigger, source string) (returnErr error) {
	if source == "notify" {
		c.mu.Lock()
		current := c.tasks[workspaceID]
		if current != nil && current.isActive() {
			current.rerun = true
			event := LifecycleEvent{OperationID: current.id, WorkspaceID: workspaceID, Phase: PhaseNotifyReceived,
				Source: source, Page: current.page, Files: current.files, Cursor: current.cursor}
			deferred := event
			deferred.Phase = PhaseNotifyDeferred
			c.mu.Unlock()
			c.emit(event)
			c.emit(deferred)
			return nil
		}
		c.mu.Unlock()
	}
	reserved := strings.HasPrefix(source, "reserved:")
	if reserved {
		source = strings.TrimPrefix(source, "reserved:")
	}
	var task *syncTask
	var err error
	if source == "continuation" || reserved {
		c.mu.Lock()
		current := c.tasks[workspaceID]
		if current == nil || !current.isActive() {
			inactiveErr := c.operationInactiveErrLocked(current, workspaceID)
			c.mu.Unlock()
			return inactiveErr
		}
		task = current
		c.mu.Unlock()
	} else {
		task, err = c.startTask(workspaceID, source)
		if err != nil {
			return err
		}
	}
	c.beginOperation(workspaceID, task.id)
	defer func() {
		if returnErr != nil {
			c.failOperation(workspaceID, task.id, returnErr)
		}
		c.finishOperation(workspaceID, task.id)
	}()
	binding, ok := c.bindingOf(workspaceID)
	if !ok {
		return fmt.Errorf("workspace %s 未绑定本地目录，请在配置里添加绑定", workspaceID)
	}
	ws, err := c.Engine.OpenWorkspace(binding.ProjectID, binding.LocalPath, c.StateDir, binding.Policy)
	if err != nil {
		return err
	}
	c.mu.Lock()
	if _, active := c.activeTaskLocked(workspaceID, task.id); !active {
		inactiveErr := c.operationInactiveErrLocked(c.tasks[workspaceID], workspaceID)
		c.mu.Unlock()
		return inactiveErr
	}
	sender := c.sender
	c.mu.Unlock()
	if sender == nil {
		return wrapLifecycleError(ErrorTransport, fmt.Errorf("设备连接已断开，无法拉取"))
	}
	if _, lockErr := c.reserveTarget(workspaceID, binding.LocalPath); lockErr != nil {
		return lockErr
	}
	if source == "notify" {
		c.emit(LifecycleEvent{OperationID: task.id, WorkspaceID: workspaceID, Phase: PhaseNotifyReceived, Source: source})
	}
	request := map[string]any{
		"workspace_id": workspaceID,
		"from_cursor":  ws.Journal.Cursor,
		"limit":        50,
	}
	if trigger != "" {
		request["trigger"] = trigger
	}
	if ws.Journal.TailUpdateTime != "" {
		request["tail_update_time"] = ws.Journal.TailUpdateTime
		request["tail_change_id"] = ws.Journal.TailChangeID
	}
	// pulling 阶段先于 sync.pull 发出：服务端按到达顺序记录相位，
	// 先发 pull 会让"已下发"之后才看到"正在拉取"。
	_ = c.sendReport("sync.progress", map[string]any{
		"workspace_id": workspaceID, "applied": 0, "total": 0, "phase": "pulling",
	})
	if err := sender.Send("sync.pull", request); err != nil {
		return wrapLifecycleError(ErrorTransport, fmt.Errorf("send sync.pull: %w", err))
	}
	c.mu.Lock()
	c.pullSentAt[workspaceID] = c.now()
	var event LifecycleEvent
	if current, active := c.activeTaskLocked(workspaceID, task.id); active {
		current.awaiting = true
		current.page++
		event = c.eventFor(current, PhasePullSent)
		event.Cursor = ws.Journal.Cursor
	}
	c.mu.Unlock()
	if event.Phase != "" {
		c.emit(event)
		c.armDeadline(workspaceID, task.id)
	}
	return nil
}

// takePullDuration 取出并清除 pulling 段的起点。没有记录（例如未经 Pull 直接
// 收到 batch）时返回 0，而不是编一个值。
func (c *Client) takePullDuration(workspaceID string) time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	sentAt, ok := c.pullSentAt[workspaceID]
	if !ok {
		return 0
	}
	delete(c.pullSentAt, workspaceID)
	return c.now().Sub(sentAt)
}

func (c *Client) bindingOf(workspaceID string) (Binding, bool) {
	for _, binding := range c.Bindings {
		if fmt.Sprint(binding.ProjectID) == workspaceID {
			return binding, true
		}
	}
	return Binding{}, false
}

func allSeqs(total int) []int {
	seqs := make([]int, 0, total)
	for i := 0; i < total; i++ {
		seqs = append(seqs, i)
	}
	return seqs
}

// Timeout 是单次同步的期望上限，供调用方设置 context。
const Timeout = 120 * time.Second
