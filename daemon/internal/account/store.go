package account

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/dirlock"
)

// Store 是桌面端账号会话在系统凭据库里的唯一所有者。
type Store struct {
	Backend  device.SecretBackend
	Service  string
	Account  string
	StateDir string
}

var storeMu sync.Mutex

// Load 从系统凭据库读取当前账号会话；不存在时返回 ErrNotLoggedIn。
func (s *Store) Load() (Session, error) {
	storeMu.Lock()
	defer storeMu.Unlock()
	lock, err := s.acquireLock()
	if err != nil {
		return Session{}, err
	}
	defer lock.Unlock()
	return s.loadLocked()
}

// Save 将登录会话写入系统凭据库并回读校验，确保真正落库成功。
func (s *Store) Save(sess Session) error {
	normalizedURL, err := NormalizeServerURL(sess.ServerURL)
	if err != nil {
		return err
	}
	if strings.TrimSpace(sess.Token) == "" {
		return errors.New("account session token cannot be empty")
	}
	sess.ServerURL = normalizedURL
	encoded, err := json.Marshal(sess)
	if err != nil {
		return fmt.Errorf("encode account session: %w", err)
	}

	storeMu.Lock()
	defer storeMu.Unlock()
	lock, err := s.acquireLock()
	if err != nil {
		return err
	}
	defer lock.Unlock()
	if err := s.backend().Probe(s.service(), s.account()); err != nil && !errors.Is(err, device.ErrSecretNotFound) {
		return fmt.Errorf("%w: %v", ErrCredentialStoreUnavailable, err)
	}
	if err := s.backend().Set(s.service(), s.account(), string(encoded)); err != nil {
		return fmt.Errorf("%w: %v", ErrCredentialStoreUnavailable, err)
	}
	readback, err := s.backend().Get(s.service(), s.account())
	if err != nil {
		return fmt.Errorf("%w: verify write failed", ErrCredentialStoreUnavailable)
	}
	if readback != string(encoded) {
		_ = s.backend().Delete(s.service(), s.account())
		return errors.New("verify account session write: read-back mismatch")
	}
	return nil
}

// Clear 从系统凭据库移除 user-session 条目；已不存在时视为幂等成功。
func (s *Store) Clear() error {
	storeMu.Lock()
	defer storeMu.Unlock()
	lock, err := s.acquireLock()
	if err != nil {
		return err
	}
	defer lock.Unlock()
	if err := s.backend().Delete(s.service(), s.account()); err != nil && !errors.Is(err, device.ErrSecretNotFound) {
		return fmt.Errorf("%w: %v", ErrCredentialStoreUnavailable, err)
	}
	return nil
}

// Location 描述账号凭据存储位置，不包含任何敏感信息。
func (s *Store) Location() string {
	return s.backend().Location(s.service(), s.account())
}

func (s *Store) loadLocked() (Session, error) {
	if err := s.backend().Probe(s.service(), s.account()); err != nil && !errors.Is(err, device.ErrSecretNotFound) {
		return Session{}, fmt.Errorf("%w: %v", ErrCredentialStoreUnavailable, err)
	}
	raw, err := s.backend().Get(s.service(), s.account())
	if errors.Is(err, device.ErrSecretNotFound) {
		return Session{}, ErrNotLoggedIn
	}
	if err != nil {
		return Session{}, fmt.Errorf("%w: %v", ErrCredentialStoreUnavailable, err)
	}
	var sess Session
	if err := json.Unmarshal([]byte(raw), &sess); err != nil {
		return Session{}, fmt.Errorf("parse account session: %w", err)
	}
	if strings.TrimSpace(sess.Token) == "" || strings.TrimSpace(sess.ServerURL) == "" {
		return Session{}, errors.New("stored account session is incomplete")
	}
	return sess, nil
}

func (s *Store) acquireLock() (*dirlock.Lock, error) {
	dir := strings.TrimSpace(s.stateDir())
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve credential state directory: %w", err)
	}
	if err := os.MkdirAll(absDir, 0o700); err != nil {
		return nil, fmt.Errorf("create credential state directory: %w", err)
	}
	lockTarget := filepath.Join(absDir, ".credential-store-lock-target")
	lockID := s.service() + "\x00" + s.account()
	return dirlock.Acquire(absDir, lockID, lockTarget)
}

func (s *Store) service() string {
	if s != nil && s.Service != "" {
		return s.Service
	}
	return DefaultServiceName
}

func (s *Store) account() string {
	if s != nil && s.Account != "" {
		return s.Account
	}
	return DefaultAccountEntry
}

func (s *Store) backend() device.SecretBackend {
	if s != nil && s.Backend != nil {
		return s.Backend
	}
	return device.DefaultSecretBackend()
}

func (s *Store) stateDir() string {
	if s != nil && strings.TrimSpace(s.StateDir) != "" {
		return s.StateDir
	}
	return device.DefaultStateDir()
}

// projectState 把持久化 Session 投影为安全 UI 视图，绝不写出 Token。
func projectState(sess Session, verifyErr string) State {
	return State{
		LoggedIn:        true,
		UserID:          sess.UserID,
		Username:        sess.Username,
		DisplayName:     sess.DisplayName,
		ServerURL:       sess.ServerURL,
		ExpiresAt:       parseJWTExpiryRFC3339(sess.Token),
		LastVerifyError: verifyErr,
	}
}

// parseJWTExpiryRFC3339 只本地解析标准 JWT payload 中的 exp 秒时间戳，不做签名校验。
func parseJWTExpiryRFC3339(token string) string {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) < 2 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims struct {
		Exp json.Number `json:"exp"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil || claims.Exp == "" {
		return ""
	}
	if sec, err := claims.Exp.Int64(); err == nil && sec > 0 {
		return time.Unix(sec, 0).UTC().Format(time.RFC3339)
	}
	if fsec, err := claims.Exp.Float64(); err == nil && fsec > 0 {
		return time.Unix(int64(fsec), 0).UTC().Format(time.RFC3339)
	}
	return ""
}
