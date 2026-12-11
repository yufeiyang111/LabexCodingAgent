// 唯一职责：管理进程内一次性 bootstrap capability、摘要索引的临时 UI session 与 host/service 撤销。
package tray

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// SessionCapability 表示本机 UI 会话允许的动作权限。
type SessionCapability string

const (
	CapabilitySync           SessionCapability = "sync"
	CapabilityShutdown       SessionCapability = "shutdown"
	CapabilityPair           SessionCapability = "pair"
	CapabilitySettings       SessionCapability = "settings"
	CapabilityWorkspaceRead  SessionCapability = "workspace-read"
	CapabilityWorkspaceWrite SessionCapability = "workspace-write"
)

var (
	// ErrInvalidBootstrap 表示 bootstrap token 不存在、格式无效或尚未绑定。
	ErrInvalidBootstrap = errors.New("bootstrap 令牌无效")
	// ErrBootstrapExpired 表示 bootstrap token 已超过短有效期。
	ErrBootstrapExpired = errors.New("bootstrap 令牌已过期")
	// ErrSessionUnauthorized 表示缺少或无效的 UI session cookie。
	ErrSessionUnauthorized = errors.New("未提供有效的会话凭据")
	// ErrSessionExpired 表示 UI session 已过期。
	ErrSessionExpired = errors.New("会话已过期")
	// ErrSessionRevoked 表示 UI session 已被宿主或服务撤销。
	ErrSessionRevoked = errors.New("会话已撤销")
	// ErrInsufficientCapability 表示当前 session 未被授予目标权限。
	ErrInsufficientCapability = errors.New("当前会话没有执行该操作的权限")
)

// UISessionConfig 配置一次性 bootstrap 与进程内临时 session 的 TTL 与时钟源。
type UISessionConfig struct {
	BootstrapTTL time.Duration
	SessionTTL   time.Duration
	Now          func() time.Time
}

// HostSessionGrant 表示为某个 service-owned UI host 签发的一次性 bootstrap 授权。
//
// BootstrapToken 仅存在于内存并在 service↔host 控制流中传递；不得落盘、记日志或写入 URL。
type HostSessionGrant struct {
	HostID         string
	BootstrapToken string
	ExpiresAt      time.Time
	Capabilities   []SessionCapability

	manager *UISessionManager
}

// Revoke 撤销该 UI host 尚未兑换的 bootstrap 及已兑换的 session。
func (g HostSessionGrant) Revoke() {
	if g.manager != nil && g.HostID != "" {
		g.manager.RevokeHost(g.HostID)
	}
}

// SessionInfo 是经验证后的脱敏会话元数据（不含任何密钥或摘要）。
type SessionInfo struct {
	HostID       string
	Capabilities []SessionCapability
	ExpiresAt    time.Time
}

type bootstrapEntry struct {
	hostID       string
	capabilities []SessionCapability
	expiresAt    time.Time
}

type sessionEntry struct {
	hostID       string
	capabilities map[SessionCapability]bool
	orderedCaps  []SessionCapability
	expiresAt    time.Time
}

type hostSessionState struct {
	bootstraps map[[32]byte]struct{}
	sessions   map[[32]byte]struct{}
	revoked    bool
}

// UISessionManager 维护内存中的短时 bootstrap 与临时 session 生命周期。
//
// 所有随机令牌均以 SHA-256 安全摘要作为内存查找键；退出或 host 结束时立即销毁。
type UISessionManager struct {
	mu           sync.Mutex
	bootstrapTTL time.Duration
	sessionTTL   time.Duration
	now          func() time.Time
	closed       bool
	hostSeq      uint64
	bootstraps   map[[32]byte]bootstrapEntry
	sessions     map[[32]byte]sessionEntry
	hosts        map[string]*hostSessionState
}

// NewUISessionManager 创建进程内 UI 会话管理器。
func NewUISessionManager(cfg UISessionConfig) *UISessionManager {
	bootstrapTTL := cfg.BootstrapTTL
	if bootstrapTTL <= 0 {
		bootstrapTTL = DefaultBootstrapTTL
	}
	sessionTTL := cfg.SessionTTL
	if sessionTTL <= 0 {
		sessionTTL = DefaultUISessionTTL
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &UISessionManager{
		bootstrapTTL: bootstrapTTL,
		sessionTTL:   sessionTTL,
		now:          nowFn,
		bootstraps:   make(map[[32]byte]bootstrapEntry),
		sessions:     make(map[[32]byte]sessionEntry),
		hosts:        make(map[string]*hostSessionState),
	}
}

// IssueBootstrap 为指定 UI host 颁发一次性短时 bootstrap capability。
// 若 hostID 为空，则自动分配唯一定位标识。
func (m *UISessionManager) IssueBootstrap(hostID string, capabilities ...SessionCapability) (HostSessionGrant, error) {
	normalizedCaps, err := normalizeSessionCapabilities(capabilities)
	if err != nil {
		return HostSessionGrant{}, err
	}
	token, digest, err := generateSecretAndDigest()
	if err != nil {
		return HostSessionGrant{}, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return HostSessionGrant{}, ErrSessionRevoked
	}
	hostID = strings.TrimSpace(hostID)
	if hostID == "" {
		m.hostSeq++
		hostID = fmt.Sprintf("ui-host-%d", m.hostSeq)
	}
	now := m.now()
	expiresAt := now.Add(m.bootstrapTTL)

	hostState := m.hosts[hostID]
	if hostState == nil {
		hostState = &hostSessionState{
			bootstraps: make(map[[32]byte]struct{}),
			sessions:   make(map[[32]byte]struct{}),
		}
		m.hosts[hostID] = hostState
	} else if hostState.revoked {
		return HostSessionGrant{}, ErrSessionRevoked
	}

	m.bootstraps[digest] = bootstrapEntry{
		hostID:       hostID,
		capabilities: normalizedCaps,
		expiresAt:    expiresAt,
	}
	hostState.bootstraps[digest] = struct{}{}

	return HostSessionGrant{
		HostID:         hostID,
		BootstrapToken: token,
		ExpiresAt:      expiresAt,
		Capabilities:   append([]SessionCapability(nil), normalizedCaps...),
		manager:        m,
	}, nil
}

// ExchangeBootstrap 原子校验并一次性消费 bootstrap token，返回新的随机 session secret。
func (m *UISessionManager) ExchangeBootstrap(token string) (string, SessionInfo, error) {
	if !isWellFormedSecret(token) {
		return "", SessionInfo{}, ErrInvalidBootstrap
	}
	bootstrapDigest := sha256.Sum256([]byte(token))

	// 先在锁外生成新 session secret，避免持有锁执行随机数读取；若后面失败直接丢弃。
	sessionSecret, sessionDigest, err := generateSecretAndDigest()
	if err != nil {
		return "", SessionInfo{}, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return "", SessionInfo{}, ErrSessionRevoked
	}

	entry, ok := m.bootstraps[bootstrapDigest]
	if !ok {
		return "", SessionInfo{}, ErrInvalidBootstrap
	}
	// 无论是否过期或已撤销，匹配到即刻销毁，保证绝对单次消费。
	delete(m.bootstraps, bootstrapDigest)
	hostState := m.hosts[entry.hostID]
	if hostState != nil {
		delete(hostState.bootstraps, bootstrapDigest)
	}

	if hostState == nil || hostState.revoked {
		return "", SessionInfo{}, ErrSessionRevoked
	}
	now := m.now()
	if !now.Before(entry.expiresAt) {
		return "", SessionInfo{}, ErrBootstrapExpired
	}

	capSet := make(map[SessionCapability]bool, len(entry.capabilities))
	for _, capName := range entry.capabilities {
		capSet[capName] = true
	}
	expiresAt := now.Add(m.sessionTTL)
	m.sessions[sessionDigest] = sessionEntry{
		hostID:       entry.hostID,
		capabilities: capSet,
		orderedCaps:  append([]SessionCapability(nil), entry.capabilities...),
		expiresAt:    expiresAt,
	}
	hostState.sessions[sessionDigest] = struct{}{}

	return sessionSecret, SessionInfo{
		HostID:       entry.hostID,
		Capabilities: append([]SessionCapability(nil), entry.capabilities...),
		ExpiresAt:    expiresAt,
	}, nil
}

// Authorize 校验 session cookie 值及所需权限。
func (m *UISessionManager) Authorize(sessionSecret string, required SessionCapability) (SessionInfo, error) {
	if !isWellFormedSecret(sessionSecret) {
		return SessionInfo{}, ErrSessionUnauthorized
	}
	digest := sha256.Sum256([]byte(sessionSecret))

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return SessionInfo{}, ErrSessionRevoked
	}
	entry, ok := m.sessions[digest]
	if !ok {
		return SessionInfo{}, ErrSessionUnauthorized
	}
	now := m.now()
	if !now.Before(entry.expiresAt) {
		m.deleteSessionLocked(digest, entry.hostID)
		return SessionInfo{}, ErrSessionExpired
	}
	hostState := m.hosts[entry.hostID]
	if hostState == nil || hostState.revoked {
		m.deleteSessionLocked(digest, entry.hostID)
		return SessionInfo{}, ErrSessionRevoked
	}
	if required != "" && !entry.capabilities[required] {
		return SessionInfo{}, ErrInsufficientCapability
	}
	return SessionInfo{
		HostID:       entry.hostID,
		Capabilities: append([]SessionCapability(nil), entry.orderedCaps...),
		ExpiresAt:    entry.expiresAt,
	}, nil
}

// RevokeHost 撤销指定 host 关联的全部未兑换 bootstrap 与活跃 session。
func (m *UISessionManager) RevokeHost(hostID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	hostState := m.hosts[hostID]
	if hostState == nil {
		return
	}
	hostState.revoked = true
	for digest := range hostState.bootstraps {
		delete(m.bootstraps, digest)
	}
	for digest := range hostState.sessions {
		delete(m.sessions, digest)
	}
	delete(m.hosts, hostID)
}

// RevokeAll 撤销全部在途 bootstrap 与活跃 session。
func (m *UISessionManager) RevokeAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	clear(m.bootstraps)
	clear(m.sessions)
	clear(m.hosts)
}

// Close 撤销所有会话并禁止继续颁发或兑换。service 退出时调用。
func (m *UISessionManager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	clear(m.bootstraps)
	clear(m.sessions)
	clear(m.hosts)
}

func (m *UISessionManager) deleteSessionLocked(digest [32]byte, hostID string) {
	delete(m.sessions, digest)
	if hostState := m.hosts[hostID]; hostState != nil {
		delete(hostState.sessions, digest)
	}
}

func normalizeSessionCapabilities(capabilities []SessionCapability) ([]SessionCapability, error) {
	if len(capabilities) == 0 {
		return nil, errors.New("至少需要声明一项会话权限")
	}
	seen := make(map[SessionCapability]struct{}, len(capabilities))
	out := make([]SessionCapability, 0, len(capabilities))
	for _, capName := range capabilities {
		switch capName {
		case CapabilitySync, CapabilityShutdown, CapabilityPair, CapabilitySettings,
			CapabilityWorkspaceRead, CapabilityWorkspaceWrite:
		default:
			return nil, fmt.Errorf("不支持的会话权限：%q", capName)
		}
		if _, dup := seen[capName]; dup {
			continue
		}
		seen[capName] = struct{}{}
		out = append(out, capName)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, nil
}

func generateSecretAndDigest() (string, [32]byte, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", [32]byte{}, fmt.Errorf("生成会话随机数失败：%w", err)
	}
	token := base64.RawURLEncoding.EncodeToString(raw[:])
	return token, sha256.Sum256([]byte(token)), nil
}

func isWellFormedSecret(token string) bool {
	if token == "" || len(token) > 256 || strings.TrimSpace(token) != token {
		return false
	}
	for i := 0; i < len(token); i++ {
		b := token[i]
		if b <= ' ' || b >= 0x7f {
			return false
		}
	}
	return true
}
