// 唯一职责：维护桌面端第三方 OAuth 登录尝试的并发安全内存状态机与超时清理。
package tray

import (
	"crypto/rand"
	"encoding/base64"
	"sync"
	"time"
)

// AccountAuthConfig 返回云端认证能力（邀请码开关、启用中的第三方登录及桌面回跳能力）。
type AccountAuthConfig struct {
	InviteCodeEnabled     bool     `json:"inviteCodeEnabled"`
	OAuthProviders        []string `json:"oauthProviders"`
	DesktopOAuthSupported bool     `json:"desktopOAuthSupported"`
	ResolvedServerURL     string   `json:"resolvedServerUrl,omitempty"`
	Error                 string   `json:"error,omitempty"`
}

// AccountOAuthStartRequest 对应 POST /api/account/oauth/start 的请求体。
type AccountOAuthStartRequest struct {
	Provider  string `json:"provider"`
	ServerURL string `json:"serverUrl,omitempty"`
}

// AccountOAuthStartResult 对应 POST /api/account/oauth/start 的成功响应。
type AccountOAuthStartResult struct {
	AttemptID string `json:"attemptId"`
	Provider  string `json:"provider"`
	Status    string `json:"status"`
}

// AccountOAuthStatusResult 对应 GET /api/account/oauth/status 的轮询响应。
type AccountOAuthStatusResult struct {
	AttemptID string              `json:"attemptId"`
	Provider  string              `json:"provider"`
	Status    string              `json:"status"`
	Message   string              `json:"message,omitempty"`
	Account   *AccountStateResult `json:"account,omitempty"`
}

// AccountOAuthCancelRequest 对应 POST /api/account/oauth/cancel。
type AccountOAuthCancelRequest struct {
	AttemptID string `json:"attemptId"`
}

type oauthAttempt struct {
	id        string
	state     string
	provider  string
	serverURL string
	status    string
	message   string
	account   *AccountStateResult
	createdAt time.Time
	expiresAt time.Time
}

type oauthFlowStore struct {
	mu    sync.Mutex
	items map[string]*oauthAttempt
	bySt  map[string]string
}

func newOAuthFlowStore() *oauthFlowStore {
	return &oauthFlowStore{
		items: map[string]*oauthAttempt{},
		bySt:  map[string]string{},
	}
}

func (s *oauthFlowStore) create(provider, serverURL string) (*oauthAttempt, bool) {
	if s == nil {
		return nil, false
	}
	id, err := randomURLToken(18)
	if err != nil {
		return nil, false
	}
	state, err := randomURLToken(24)
	if err != nil {
		return nil, false
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(now)
	for len(s.items) >= accountOAuthMaxPending {
		s.evictOldestLocked()
	}
	att := &oauthAttempt{
		id:        id,
		state:     state,
		provider:  provider,
		serverURL: serverURL,
		status:    "pending",
		createdAt: now,
		expiresAt: now.Add(accountOAuthAttemptMaxAge),
	}
	s.items[id] = att
	s.bySt[state] = id
	return att, true
}

func (s *oauthFlowStore) consumeByState(state string) (*oauthAttempt, bool) {
	if s == nil || state == "" {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(time.Now())
	id, ok := s.bySt[state]
	if !ok {
		return nil, false
	}
	delete(s.bySt, state)
	att, ok := s.items[id]
	if !ok || att.status != "pending" {
		return nil, false
	}
	copied := *att
	return &copied, true
}

func (s *oauthFlowStore) finish(id, status, message string, acc *AccountStateResult) {
	if s == nil || id == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if att, ok := s.items[id]; ok {
		delete(s.bySt, att.state)
		att.status = status
		att.message = message
		att.account = acc
	}
}

func (s *oauthFlowStore) status(id string) (AccountOAuthStatusResult, bool) {
	if s == nil || id == "" {
		return AccountOAuthStatusResult{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(time.Now())
	att, ok := s.items[id]
	if !ok {
		return AccountOAuthStatusResult{}, false
	}
	return AccountOAuthStatusResult{
		AttemptID: att.id,
		Provider:  att.provider,
		Status:    att.status,
		Message:   att.message,
		Account:   att.account,
	}, true
}

func (s *oauthFlowStore) cancel(id string) bool {
	if s == nil || id == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	att, ok := s.items[id]
	if !ok {
		return false
	}
	delete(s.bySt, att.state)
	if att.status == "pending" {
		att.status = "cancelled"
		att.message = "已取消第三方登录"
	}
	return true
}

func (s *oauthFlowStore) pruneLocked(now time.Time) {
	for id, att := range s.items {
		if !now.Before(att.expiresAt) {
			delete(s.bySt, att.state)
			delete(s.items, id)
		}
	}
}

func (s *oauthFlowStore) evictOldestLocked() {
	var oldestID string
	var oldestAt time.Time
	for id, att := range s.items {
		if oldestID == "" || att.createdAt.Before(oldestAt) {
			oldestID = id
			oldestAt = att.createdAt
		}
	}
	if oldestID != "" {
		if att, ok := s.items[oldestID]; ok {
			delete(s.bySt, att.state)
		}
		delete(s.items, oldestID)
	}
}

func randomURLToken(nBytes int) (string, error) {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}
