// 唯一职责：维护从现有权威设备/配置/游标/通道源派生的只读状态快照与订阅分发。
package tray

import (
	"runtime"
	"sort"
	"sync"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
)

// IdentitySnapshot 描述系统凭据库中的公开设备摘要（严禁包含 RefreshToken）。
type IdentitySnapshot struct {
	Paired bool `json:"paired"`
	// PairedKnown=false 表示「暂时无法确认」：还没成功读过凭据库。
	// 此时 Paired=false 不代表未配对。
	PairedKnown bool `json:"pairedKnown"`
	// CredentialRefreshFailed 表示已确认配对，但最近一次刷新凭据失败。
	CredentialRefreshFailed bool `json:"credentialRefreshFailed,omitempty"`
	// NeverRead 表示从未成功读过凭据库（service 刚启动）。
	// 它与 CredentialError 同时出现时优先表达「未知」：此时还不能断定
	// 是未配对，也不该让页面给出「凭据库不可用」这种可操作错误。
	NeverRead          bool   `json:"-"`
	CredentialError    string `json:"credentialError,omitempty"`
	CredentialLocation string `json:"credentialLocation,omitempty"`
	DeviceID           string `json:"deviceId,omitempty"`
	DeviceName         string `json:"deviceName,omitempty"`
	ServerURL          string `json:"serverUrl,omitempty"`
}

// BindingStatus 是工作区目录绑定与本地已应用游标的只读视图。
type BindingStatus struct {
	ProjectID   int    `json:"projectId"`
	LocalPath   string `json:"localPath"`
	Cursor      int64  `json:"cursor"`
	CursorError string `json:"cursorError,omitempty"`
}

// SyncRecord 是内存保留的最近同步观测事件（非持久化第二事实源）。
type SyncRecord struct {
	WorkspaceID  string    `json:"workspaceId"`
	OperationID  uint64    `json:"operationId,omitempty"`
	State        string    `json:"state,omitempty"`
	Page         int       `json:"page,omitempty"`
	Cursor       int64     `json:"cursor,omitempty"`
	Files        int       `json:"files"`
	AppliedFiles int       `json:"appliedFiles"`
	PullingMS    int64     `json:"pullingMs"`
	VerifyingMS  int64     `json:"verifyingMs"`
	ApplyingMS   int64     `json:"applyingMs"`
	JournalMS    int64     `json:"journalMs"`
	TotalMS      int64     `json:"totalMs"`
	Error        string    `json:"error,omitempty"`
	ErrorKind    string    `json:"errorKind,omitempty"`
	RecordedAt   time.Time `json:"recordedAt"`
}

// Snapshot 是托盘菜单与本地只读 UI 共用的脱敏状态视图。
type Snapshot struct {
	DaemonVersion      string `json:"daemonVersion"`
	OS                 string `json:"os"`
	Arch               string `json:"arch"`
	StateDir           string `json:"stateDir,omitempty"`
	ConfigPath         string `json:"configPath,omitempty"`
	CredentialLocation string `json:"credentialLocation,omitempty"`
	Paired             bool   `json:"paired"`
	// PairedKnown=false 表示配对状态暂时无法确认（不是未配对）。
	PairedKnown bool `json:"pairedKnown"`
	// CredentialRefreshFailed 表示已确认配对但最近一次刷新失败。
	CredentialRefreshFailed bool            `json:"credentialRefreshFailed,omitempty"`
	CredentialError         string          `json:"credentialError,omitempty"`
	DeviceID                string          `json:"deviceId,omitempty"`
	DeviceName              string          `json:"deviceName,omitempty"`
	ServerURL               string          `json:"serverUrl,omitempty"`
	ConnectionState         string          `json:"connectionState"`
	ConnectionLabel         string          `json:"connectionLabel"`
	ConnectionDetail        string          `json:"connectionDetail,omitempty"`
	LastStateAt             time.Time       `json:"lastStateAt,omitempty"`
	PendingCount            int             `json:"pendingCount"`
	PendingWorkspaces       []string        `json:"pendingWorkspaces,omitempty"`
	Syncing                 bool            `json:"syncing"`
	LastSyncMessage         string          `json:"lastSyncMessage,omitempty"`
	Capabilities            map[string]bool `json:"capabilities"`
	TraySupported           bool            `json:"traySupported"`
	DashboardURL            string          `json:"dashboardUrl,omitempty"`
	Bindings                []BindingStatus `json:"bindings"`
	ActiveSyncs             []SyncActivity  `json:"activeSyncs"`
	RecentSyncs             []SyncRecord    `json:"recentSyncs"`
}

// AuthoritativeSources 注入各类权威状态读取入口，防止 tray 包直接触碰底层存储文件。
type AuthoritativeSources struct {
	DaemonVersion string
	StateDir      string
	ConfigPath    string
	TraySupported bool
	ReadIdentity  func() IdentitySnapshot
	ReadBindings  func() ([]BindingStatus, error)
}

// StateHub 聚合权威状态源并向托盘宿主广播状态变化。
type StateHub struct {
	sources AuthoritativeSources

	mu          sync.RWMutex
	snapshot    Snapshot
	channelSeen bool
	nextSubID   int
	subscribers map[int]func(Snapshot)
	// acceptingRequests 在 cleanup 开始后为 false：只读页面不再接受新请求。
	acceptingRequests bool
	// terminalLatched 在投影进入终态错误后为 true：后续刷新不得把它改回去。
	terminalLatched   bool
	activities        map[string]SyncActivity
	latestOperation   map[string]uint64
	terminalOperation map[string]uint64
	// stats 是可选的统计落库出口；nil 表示不落库。
	stats *StatsStore
	// runTimings 累计每个 workspace 当前同步（可能多页）的四段耗时。
	runTimings map[string]*syncRunTimings
}

// NewStateHub 创建只读状态投影中心。
func NewStateHub(sources AuthoritativeSources) *StateHub {
	snap := Snapshot{
		DaemonVersion:   sources.DaemonVersion,
		OS:              runtime.GOOS,
		Arch:            runtime.GOARCH,
		StateDir:        sources.StateDir,
		ConfigPath:      sources.ConfigPath,
		TraySupported:   sources.TraySupported,
		ConnectionState: ConnectionStateConnecting,
		ConnectionLabel: ConnectionLabel(ConnectionStateConnecting),
		Capabilities: map[string]bool{
			"sync":    true,
			"exec":    false,
			"ruleset": false,
		},
		Bindings:    []BindingStatus{},
		ActiveSyncs: []SyncActivity{},
		RecentSyncs: []SyncRecord{},
	}
	return &StateHub{
		sources:           sources,
		snapshot:          snap,
		subscribers:       make(map[int]func(Snapshot)),
		activities:        make(map[string]SyncActivity),
		latestOperation:   make(map[string]uint64),
		terminalOperation: make(map[string]uint64),
		runTimings:        make(map[string]*syncRunTimings),
		acceptingRequests: true,
	}
}

// SetAcceptingRequests 在 cleanup 开始时关闭对外只读服务的受理。
//
// 它不影响已连接调用方读取当前快照，只保证 cleanup 期间不再开始新的工作。
func (h *StateHub) SetAcceptingRequests(accepting bool) {
	h.mu.Lock()
	h.acceptingRequests = accepting
	h.mu.Unlock()
}

// AcceptingRequests 报告当前是否仍对外受理只读请求。
func (h *StateHub) AcceptingRequests() bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.acceptingRequests
}

// RefreshFromSources 从权威来源重新读取设备身份与绑定游标。
func (h *StateHub) RefreshFromSources() {
	var id IdentitySnapshot
	if h.sources.ReadIdentity != nil {
		id = h.sources.ReadIdentity()
	}
	var bindings []BindingStatus
	var bindErr error
	if h.sources.ReadBindings != nil {
		bindings, bindErr = h.sources.ReadBindings()
	}

	h.mu.Lock()
	h.snapshot.Paired = id.Paired
	// Paired=true 必然蕴含 PairedKnown=true：读到凭据本身就是已知事实。
	// 带了 CredentialError 说明这次读取真的失败了，也是已知状态。
	h.snapshot.PairedKnown = id.PairedKnown || id.Paired || id.CredentialError != ""
	if id.NeverRead {
		// 从未成功读过：未知优先于「这次读取失败」。
		h.snapshot.PairedKnown = false
	}
	h.snapshot.CredentialRefreshFailed = id.CredentialRefreshFailed
	h.snapshot.CredentialError = id.CredentialError
	h.snapshot.CredentialLocation = id.CredentialLocation
	h.snapshot.DeviceID = id.DeviceID
	h.snapshot.DeviceName = id.DeviceName
	h.snapshot.ServerURL = id.ServerURL
	switch {
	case !h.snapshot.PairedKnown:
		// 从未成功读过凭据库：未知，不是未配对，也不是「凭证库不可用」的
		// 可操作错误——用户此时不该被提示重新配对。
		h.snapshot.ConnectionState = ConnectionStateUnknown
		h.snapshot.ConnectionLabel = ConnectionLabel(ConnectionStateUnknown)
		if id.CredentialError != "" {
			h.snapshot.ConnectionDetail = id.CredentialError
		} else if h.snapshot.ConnectionDetail == "" {
			h.snapshot.ConnectionDetail = "正在读取本机凭据状态"
		}
	case id.CredentialError != "":
		h.snapshot.ConnectionState = ConnectionStateError
		h.snapshot.ConnectionLabel = ConnectionLabel(ConnectionStateError)
		h.snapshot.ConnectionDetail = id.CredentialError
	case !h.snapshot.Paired:
		h.snapshot.ConnectionState = ConnectionStateUnpaired
		h.snapshot.ConnectionLabel = ConnectionLabel(ConnectionStateUnpaired)
		if h.snapshot.ConnectionDetail == "" {
			h.snapshot.ConnectionDetail = "请使用 labex-daemon pair 配对"
		}
	case h.terminalLatched:
		// 已投影的终态（revoked / protocol / 初始化失败）不能被「凭据仍可读」
		// 覆盖回旧状态：刷新只更新身份与绑定，不撤销已经发生的错误。
	case !h.channelSeen:
		h.snapshot.ConnectionState = ConnectionStateConnecting
		h.snapshot.ConnectionLabel = ConnectionLabel(ConnectionStateConnecting)
	}
	if bindErr != nil {
		h.snapshot.LastSyncMessage = bindErr.Error()
	} else {
		sorted := append([]BindingStatus(nil), bindings...)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i].ProjectID < sorted[j].ProjectID })
		h.snapshot.Bindings = sorted
	}
	snap := cloneSnapshot(h.snapshot)
	subs := h.copySubscribersLocked()
	h.mu.Unlock()

	notifySubscribers(subs, snap)
}

// SetConnectionState 记录设备通道推送的连接状态变化。
func (h *StateHub) SetConnectionState(state, detail string, pendingCount int, pendingWS []string) {
	h.mu.Lock()
	h.channelSeen = true
	h.snapshot.ConnectionState = state
	h.snapshot.ConnectionLabel = ConnectionLabel(state)
	h.snapshot.ConnectionDetail = detail
	h.snapshot.LastStateAt = time.Now()
	h.snapshot.PendingCount = pendingCount
	h.snapshot.PendingWorkspaces = append([]string(nil), pendingWS...)
	if state == device.StateRevoked {
		h.snapshot.Paired = false
	}
	// 终态错误锁定：revoked/protocol 之后，凭据刷新不能把页面改回 connected。
	if state == ConnectionStateError {
		h.terminalLatched = true
	} else {
		h.terminalLatched = false
	}
	snap := cloneSnapshot(h.snapshot)
	subs := h.copySubscribersLocked()
	h.mu.Unlock()

	notifySubscribers(subs, snap)
}

// SetDashboardURL 更新本地只读状态 UI 地址。
func (h *StateHub) SetDashboardURL(rawURL string) {
	h.mu.Lock()
	h.snapshot.DashboardURL = rawURL
	snap := cloneSnapshot(h.snapshot)
	subs := h.copySubscribersLocked()
	h.mu.Unlock()

	notifySubscribers(subs, snap)
}

// SetSyncing 只更新手动触发的说明；活动状态由 Client observer 唯一决定。
func (h *StateHub) SetSyncing(active bool, message string) {
	h.mu.Lock()
	h.snapshot.Syncing = len(h.activities) != 0
	if message != "" {
		h.snapshot.LastSyncMessage = message
	}
	snap := cloneSnapshot(h.snapshot)
	subs := h.copySubscribersLocked()
	h.mu.Unlock()

	notifySubscribers(subs, snap)
}

// Snapshot 返回当前状态快照的安全副本。
func (h *StateHub) Snapshot() Snapshot {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return cloneSnapshot(h.snapshot)
}

// Subscribe 订阅状态变更，返回取消订阅函数。
func (h *StateHub) Subscribe(fn func(Snapshot)) func() {
	if fn == nil {
		return func() {}
	}
	h.mu.Lock()
	h.nextSubID++
	id := h.nextSubID
	h.subscribers[id] = fn
	h.mu.Unlock()

	return func() {
		h.mu.Lock()
		delete(h.subscribers, id)
		h.mu.Unlock()
	}
}

func (h *StateHub) copySubscribersLocked() []func(Snapshot) {
	out := make([]func(Snapshot), 0, len(h.subscribers))
	for _, fn := range h.subscribers {
		out = append(out, fn)
	}
	return out
}

func notifySubscribers(subs []func(Snapshot), snap Snapshot) {
	for _, fn := range subs {
		fn(cloneSnapshot(snap))
	}
}

func cloneSnapshot(s Snapshot) Snapshot {
	cp := s
	if s.PendingWorkspaces != nil {
		cp.PendingWorkspaces = append([]string(nil), s.PendingWorkspaces...)
	}
	if s.Bindings != nil {
		cp.Bindings = append([]BindingStatus(nil), s.Bindings...)
	} else {
		cp.Bindings = []BindingStatus{}
	}
	if s.ActiveSyncs != nil {
		cp.ActiveSyncs = append([]SyncActivity(nil), s.ActiveSyncs...)
	} else {
		cp.ActiveSyncs = []SyncActivity{}
	}
	if s.RecentSyncs != nil {
		cp.RecentSyncs = append([]SyncRecord(nil), s.RecentSyncs...)
	} else {
		cp.RecentSyncs = []SyncRecord{}
	}
	if s.Capabilities != nil {
		cp.Capabilities = make(map[string]bool, len(s.Capabilities))
		for k, v := range s.Capabilities {
			cp.Capabilities[k] = v
		}
	}
	return cp
}
