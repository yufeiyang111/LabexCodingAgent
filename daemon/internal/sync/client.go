// client.go 是 daemon 侧的同步编排：收到 sync.notify 后拉取、落盘、回报。
//
// 它不碰 WebSocket：发消息通过 Sender 接口，收消息由 Runner 转进来。
// 这样同步编排可以在没有连接的情况下被测试，也不会让 internal/sync
// 反向依赖 internal/device（后者已经知道了"消息类型"这一层）。
package sync

import (
	"context"
	"encoding/base64"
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

	mu       sync.Mutex
	sender   Sender
	channels map[string]*wireBatch
	// pullSentAt 记录每个 workspace 的 sync.pull 发出时刻，用来量 pulling 段。
	pullSentAt map[string]time.Time
	// active 记录正在同步的 workspace，防同一 workspace 并发写同一目录。
	active map[string]struct{}
	// activeDirs 记录正在写入的规范目录，防止不同 workspace 指向同一目录并发写盘（FR-T-08）。
	activeDirs map[string]string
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
		active:     map[string]struct{}{},
		activeDirs: map[string]string{},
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
	defer c.mu.Unlock()
	c.sender = nil
	c.channels = map[string]*wireBatch{}
	c.pullSentAt = map[string]time.Time{}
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
	case "sync.batch":
		return c.handleBatch(ctx, payload)
	case "sync.batch.chunk":
		return c.handleChunk(ctx, payload)
	default:
		return nil
	}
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
	return c.pullWithTrigger(ctx, notify.WorkspaceID, notify.Trigger)
}

// Pull 按本地游标向云端要下一批。
//
// 游标来自 journal 而不是内存：进程重启后内存是空的，而 journal 记着
// "上次写到哪"。用内存游标会让重启后的第一次同步重放全部历史。
func (c *Client) Pull(ctx context.Context, workspaceID string) error {
	return c.pullWithTrigger(ctx, workspaceID, "")
}

func (c *Client) pullWithTrigger(_ context.Context, workspaceID, trigger string) error {
	binding, ok := c.bindingOf(workspaceID)
	if !ok {
		return fmt.Errorf("workspace %s 未绑定本地目录，请在配置里添加绑定", workspaceID)
	}
	ws, err := c.Engine.OpenWorkspace(binding.ProjectID, binding.LocalPath, c.StateDir, binding.Policy)
	if err != nil {
		return err
	}
	c.mu.Lock()
	sender := c.sender
	c.mu.Unlock()
	if sender == nil {
		return fmt.Errorf("设备连接已断开，无法拉取")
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
		return fmt.Errorf("send sync.pull: %w", err)
	}
	c.mu.Lock()
	c.pullSentAt[workspaceID] = time.Now()
	c.mu.Unlock()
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
	return time.Since(sentAt)
}

// handleBatch 处理 sync.batch 信封：单帧直接应用，分片等收齐，HTTP 走下载。
func (c *Client) handleBatch(ctx context.Context, payload json.RawMessage) error {
	var envelope struct {
		WorkspaceID  string                    `json:"workspace_id"`
		BatchID      string                    `json:"batch_id"`
		Channel      string                    `json:"channel"`
		PayloadBytes int64                     `json:"payload_bytes"`
		PackageHash  string                    `json:"package_hash"`
		TotalChunks  int                       `json:"total_chunks"`
		HasMore      bool                      `json:"has_more"`
		NextCursor   WireCursor                `json:"next_cursor"`
		Payload      string                    `json:"payload"`
		Ticket       *transport.DownloadTicket `json:"ticket"`
	}
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return fmt.Errorf("decode sync.batch: %w", err)
	}
	if envelope.WorkspaceID == "" {
		return fmt.Errorf("sync.batch without workspace_id")
	}
	switch envelope.Channel {
	case "wss-single-frame":
		raw, err := base64.StdEncoding.DecodeString(envelope.Payload)
		if err != nil {
			return fmt.Errorf("decode single frame payload: %w", err)
		}
		actualHash := payloadSHA256(raw)
		if envelope.PackageHash != "" && !strings.EqualFold(actualHash, envelope.PackageHash) {
			return fmt.Errorf("%w: batch %s (expected %s, got %s)",
				transport.ErrPackageHashMismatch, envelope.BatchID, envelope.PackageHash, actualHash)
		}
		reportHash := envelope.PackageHash
		if reportHash == "" {
			reportHash = actualHash
		}
		if err := c.sendBatchComplete(envelope.WorkspaceID, envelope.BatchID, reportHash); err != nil {
			return err
		}
		return c.applyPayload(ctx, envelope.WorkspaceID, envelope.NextCursor, raw, envelope.HasMore)
	case "wss-chunked":
		c.mu.Lock()
		c.channels[envelope.BatchID] = &wireBatch{
			workspaceID:  envelope.WorkspaceID,
			batchID:      envelope.BatchID,
			channel:      envelope.Channel,
			payloadBytes: envelope.PayloadBytes,
			packageHash:  envelope.PackageHash,
			totalChunks:  envelope.TotalChunks,
			hasMore:      envelope.HasMore,
			nextCursor:   envelope.NextCursor,
		}
		c.mu.Unlock()
		return nil
	case "http-download":
		if envelope.Ticket == nil {
			return fmt.Errorf("http-download batch without ticket")
		}
		return c.applyDownload(ctx, envelope.WorkspaceID, envelope.BatchID, envelope.NextCursor,
			envelope.HasMore, *envelope.Ticket, envelope.PackageHash)
	default:
		return fmt.Errorf("unknown sync channel %q", envelope.Channel)
	}
}

// handleChunk 收一片。收齐后整包校验 → 应用 → 回报。
func (c *Client) handleChunk(ctx context.Context, payload json.RawMessage) error {
	var frame transport.ChunkFrame
	if err := json.Unmarshal(payload, &frame); err != nil {
		return fmt.Errorf("decode sync.batch.chunk: %w", err)
	}
	c.mu.Lock()
	batch := c.channels[frame.BatchID]
	if batch == nil {
		c.mu.Unlock()
		// 没有信封的分片必然是乱序或陈旧投递。回 ack 让云端重发，
		// 而不是静默丢弃——静默会让这次同步停在"等片"状态直到超时。
		return c.ackMissing(frame.WorkspaceID, frame.BatchID, allSeqs(frame.Total))
	}
	if batch.reassembler == nil {
		batch.reassembler = transport.NewReassembler(c.Engine.Transport, c.Engine.Limits.MaxBatchBytes)
	}
	// Accept 在锁内调用：Reassembler 的槽位 map 不是并发安全的，
	// 而未来若把消息处理移出读循环（并行处理多条），没有这把锁就会出现
	// "同一 seq 收到两份"以外的、更难复现的写入交错。
	pkg, missing, err := batch.reassembler.Accept(frame)
	nextCursor := batch.nextCursor
	workspaceID := batch.workspaceID
	hasMore := batch.hasMore
	packageHash := batch.packageHash
	totalChunks := batch.totalChunks
	if totalChunks <= 0 {
		totalChunks = frame.Total
	}
	if err == nil && pkg != nil {
		actualHash := payloadSHA256(pkg.Payload)
		if packageHash != "" && !strings.EqualFold(actualHash, packageHash) {
			// 整包哈希不符：重置重组器但保留 wireBatch 元数据，以便重传分片后继续校验。
			batch.reassembler = nil
			c.mu.Unlock()
			if ackErr := c.ackMissing(workspaceID, frame.BatchID, allSeqs(totalChunks)); ackErr != nil {
				return fmt.Errorf("%w: batch %s (expected %s, got %s); ack: %v",
					transport.ErrPackageHashMismatch, frame.BatchID, packageHash, actualHash, ackErr)
			}
			return fmt.Errorf("%w: batch %s (expected %s, got %s)",
				transport.ErrPackageHashMismatch, frame.BatchID, packageHash, actualHash)
		}
		delete(c.channels, frame.BatchID)
		c.mu.Unlock()
		reportHash := packageHash
		if reportHash == "" {
			reportHash = actualHash
		}
		if err := c.sendBatchComplete(workspaceID, frame.BatchID, reportHash); err != nil {
			return err
		}
		return c.applyPayload(ctx, workspaceID, nextCursor, pkg.Payload, hasMore)
	}
	c.mu.Unlock()

	if err != nil {
		return fmt.Errorf("accept chunk seq %d: %w", frame.Seq, err)
	}
	if pkg == nil {
		return c.ackMissing(workspaceID, frame.BatchID, missing)
	}
	return nil
}

func (c *Client) bindingOf(workspaceID string) (Binding, bool) {
	for _, binding := range c.Bindings {
		if fmt.Sprint(binding.ProjectID) == workspaceID {
			return binding, true
		}
	}
	return Binding{}, false
}

// acquire 占住一个 workspace，避免同一目录被两次同步并发写。
func (c *Client) acquire(workspaceID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, busy := c.active[workspaceID]; busy {
		return false
	}
	c.active[workspaceID] = struct{}{}
	return true
}

func (c *Client) release(workspaceID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.active, workspaceID)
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
