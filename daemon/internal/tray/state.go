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
	Paired             bool   `json:"paired"`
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
	WorkspaceID string    `json:"workspaceId"`
	Files       int       `json:"files"`
	PullingMS   int64     `json:"pullingMs"`
	VerifyingMS int64     `json:"verifyingMs"`
	ApplyingMS  int64     `json:"applyingMs"`
	JournalMS   int64     `json:"journalMs"`
	TotalMS     int64     `json:"totalMs"`
	Error       string    `json:"error,omitempty"`
	RecordedAt  time.Time `json:"recordedAt"`
}

// Snapshot 是托盘菜单与本地只读 UI 共用的脱敏状态视图。
type Snapshot struct {
	DaemonVersion      string          `json:"daemonVersion"`
	OS                 string          `json:"os"`
	Arch               string          `json:"arch"`
	StateDir           string          `json:"stateDir,omitempty"`
	ConfigPath         string          `json:"configPath,omitempty"`
	CredentialLocation string          `json:"credentialLocation,omitempty"`
	Paired             bool            `json:"paired"`
	CredentialError    string          `json:"credentialError,omitempty"`
	DeviceID           string          `json:"deviceId,omitempty"`
	DeviceName         string          `json:"deviceName,omitempty"`
	ServerURL          string          `json:"serverUrl,omitempty"`
	ConnectionState    string          `json:"connectionState"`
	ConnectionLabel    string          `json:"connectionLabel"`
	ConnectionDetail   string          `json:"connectionDetail,omitempty"`
	LastStateAt        time.Time       `json:"lastStateAt,omitempty"`
	PendingCount       int             `json:"pendingCount"`
	PendingWorkspaces  []string        `json:"pendingWorkspaces,omitempty"`
	Syncing            bool            `json:"syncing"`
	LastSyncMessage    string          `json:"lastSyncMessage,omitempty"`
	Capabilities       map[string]bool `json:"capabilities"`
	TraySupported      bool            `json:"traySupported"`
	DashboardURL       string          `json:"dashboardUrl,omitempty"`
	Bindings           []BindingStatus `json:"bindings"`
	RecentSyncs        []SyncRecord    `json:"recentSyncs"`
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
		RecentSyncs: []SyncRecord{},
	}
	return &StateHub{
		sources:     sources,
		snapshot:    snap,
		subscribers: make(map[int]func(Snapshot)),
	}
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
	h.snapshot.CredentialError = id.CredentialError
	h.snapshot.CredentialLocation = id.CredentialLocation
	h.snapshot.DeviceID = id.DeviceID
	h.snapshot.DeviceName = id.DeviceName
	h.snapshot.ServerURL = id.ServerURL
	if id.CredentialError != "" {
		h.snapshot.ConnectionState = ConnectionStateError
		h.snapshot.ConnectionLabel = ConnectionLabel(ConnectionStateError)
		h.snapshot.ConnectionDetail = id.CredentialError
	} else if !id.Paired {
		h.snapshot.ConnectionState = ConnectionStateUnpaired
		h.snapshot.ConnectionLabel = ConnectionLabel(ConnectionStateUnpaired)
		if h.snapshot.ConnectionDetail == "" {
			h.snapshot.ConnectionDetail = "请使用 labex-daemon pair 配对"
		}
	} else if !h.channelSeen {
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

// SetSyncing 更新主动同步执行状态标志。
func (h *StateHub) SetSyncing(active bool, message string) {
	h.mu.Lock()
	h.snapshot.Syncing = active
	if message != "" {
		h.snapshot.LastSyncMessage = message
	}
	snap := cloneSnapshot(h.snapshot)
	subs := h.copySubscribersLocked()
	h.mu.Unlock()

	notifySubscribers(subs, snap)
}

// RecordSyncTimings 记入一条同步耗时记录并重新读取绑定游标。
func (h *StateHub) RecordSyncTimings(workspaceID string, files int, pulling, verifying, applying, journal, total time.Duration) {
	rec := SyncRecord{
		WorkspaceID: workspaceID,
		Files:       files,
		PullingMS:   pulling.Milliseconds(),
		VerifyingMS: verifying.Milliseconds(),
		ApplyingMS:  applying.Milliseconds(),
		JournalMS:   journal.Milliseconds(),
		TotalMS:     total.Milliseconds(),
		RecordedAt:  time.Now(),
	}
	h.appendRecord(rec, "")
	h.RefreshFromSources()
}

// RecordSyncFailure 记入一条同步失败记录。
func (h *StateHub) RecordSyncFailure(workspaceID string, err error) {
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	rec := SyncRecord{
		WorkspaceID: workspaceID,
		Error:       msg,
		RecordedAt:  time.Now(),
	}
	h.appendRecord(rec, msg)
}

func (h *StateHub) appendRecord(rec SyncRecord, msg string) {
	h.mu.Lock()
	records := append([]SyncRecord{rec}, h.snapshot.RecentSyncs...)
	if len(records) > DefaultMaxRecentSyncRecords {
		records = records[:DefaultMaxRecentSyncRecords]
	}
	h.snapshot.RecentSyncs = records
	if msg != "" {
		h.snapshot.LastSyncMessage = msg
	} else if rec.WorkspaceID != "" {
		h.snapshot.LastSyncMessage = "最近同步：project " + rec.WorkspaceID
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
