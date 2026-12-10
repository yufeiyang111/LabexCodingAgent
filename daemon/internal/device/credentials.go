// Package device 管理 daemon 与云端之间的设备身份与长连接。
//
// 与 internal/sync 的分工：sync 决定"拿到变更后怎么落盘"，device 决定
// "怎么证明自己是谁、怎么保持在线、怎么被通知"。两者不互相引用。
package device

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/dirlock"
)

// Credentials 是配对成功后持久化的设备身份。
// RefreshToken 是唯一能换取 session ticket 的凭据，只保存在系统凭据库。
type Credentials struct {
	DeviceID     string `json:"deviceId"`
	RefreshToken string `json:"refreshToken"`
	ServerURL    string `json:"serverUrl"`
	DeviceName   string `json:"deviceName"`
}

// String 与 GoString 避免格式化 credentials 时暴露 refresh token。
func (c Credentials) String() string {
	return fmt.Sprintf("Credentials{DeviceID:%q, RefreshToken:[REDACTED], ServerURL:%q, DeviceName:%q}", c.DeviceID, c.ServerURL, c.DeviceName)
}

func (c Credentials) GoString() string { return c.String() }

var (
	ErrNoCredentials              = errors.New("device not paired: no credentials in system credential store")
	ErrCredentialStoreUnavailable = errors.New("system credential store unavailable")
	ErrSecretNotFound             = errors.New("credential not found in OS keyring")
	errCredentialTooBig           = errors.New("credentials exceed OS keyring size limit (2560 bytes)")
)

const (
	// DefaultCredentialService 是系统凭据库中的服务名。
	DefaultCredentialService = "LabexAgent"
	// DefaultCredentialAccount 是设备凭据条目的账户名。
	DefaultCredentialAccount = "device-credentials"
	credentialProbeAccount   = "device-store-probe-v1"
	maxCredentialBlobBytes   = 2560
)

// SecretBackend 读写 Windows Credential Manager 或 Linux Secret Service。
// Get 和 Delete 在条目不存在时返回 ErrSecretNotFound；不支持文件回退。
type SecretBackend interface {
	Get(service, account string) (string, error)
	Set(service, account, secret string) error
	Delete(service, account string) error
	Probe(service, account string) error
	Location(service, account string) string
}

// CredentialStore 是设备凭据的唯一持久化所有者。
// LegacyPath 只用于一次性迁移/清理旧 device.json；新凭据永不写文件。
type CredentialStore struct {
	Backend    SecretBackend
	Service    string
	Account    string
	LegacyPath string
	removeFile func(string) error
}

var credentialStoreMu sync.Mutex

// StateDirEnv 是覆盖默认状态目录的环境变量。
//
// 它让安装器把 config、journal、locks 与 ui-profile 放到用户选定的位置，
// 而不必把可执行文件挪走。凭据不受影响：它们存在系统凭据库的固定条目里，
// 换目录不会迁移已配对的身份。
const StateDirEnv = "LABEX_AGENT_STATE_DIR"

// DefaultStateDir 返回 config、journal 与历史 device.json 的状态目录。
//
// 优先级：StateDirEnv > 安装器记录的注册表值 > 平台默认位置。
func DefaultStateDir() string {
	if override := strings.TrimSpace(os.Getenv(StateDirEnv)); override != "" {
		return override
	}
	if override := installedStateDir(); override != "" {
		return override
	}
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		return filepath.Join(local, "LabexAgent")
	}
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "labex-agent")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".", ".labex-agent")
	}
	return filepath.Join(home, ".config", "labex-agent")
}

// DefaultCredentialPath 返回仅供迁移的历史明文 device.json 路径。
func DefaultCredentialPath() string { return filepath.Join(DefaultStateDir(), "device.json") }

// Load 从系统凭据库读取凭据；不存在时安全迁移历史明文文件。
func (s *CredentialStore) Load() (Credentials, error) {
	credentialStoreMu.Lock()
	defer credentialStoreMu.Unlock()
	lock, err := s.acquireLock()
	if err != nil {
		return Credentials{}, err
	}
	defer lock.Unlock()
	return s.loadLocked()
}

func (s *CredentialStore) loadLocked() (Credentials, error) {
	if err := s.preflightLocked(); err != nil {
		return Credentials{}, s.unavailableWithLegacy(err)
	}
	value, err := s.backend().Get(s.service(), s.account())
	if err == nil {
		credentials, err := parseCredentials([]byte(value), "system credential store")
		if err != nil {
			return Credentials{}, err
		}
		if _, err := os.Stat(s.legacyPath()); err == nil {
			// Re-write and verify before removing a legacy plaintext file,
			// including cleanup retries after an earlier deletion failure.
			if err := s.saveVerifiedLocked(credentials); err != nil {
				return Credentials{}, err
			}
			if err := s.removeLegacyLocked(); err != nil {
				return Credentials{}, err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return Credentials{}, fmt.Errorf("inspect legacy credentials %s: %w", s.legacyPath(), err)
		}
		return credentials, nil
	}
	if !errors.Is(err, ErrSecretNotFound) {
		return Credentials{}, s.unavailableWithLegacy(err)
	}

	// A keyring miss is the only condition that permits reading the legacy file.
	content, err := os.ReadFile(s.legacyPath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Credentials{}, ErrNoCredentials
		}
		return Credentials{}, fmt.Errorf("read legacy plaintext credentials %s: %w", s.legacyPath(), err)
	}
	credentials, err := parseCredentials(stripBOM(content), s.legacyPath())
	if err != nil {
		return Credentials{}, err
	}
	if err := s.saveVerifiedLocked(credentials); err != nil {
		return Credentials{}, fmt.Errorf("migrate legacy plaintext credentials; file retained at %s: %w", s.legacyPath(), err)
	}
	if err := s.removeLegacyLocked(); err != nil {
		return Credentials{}, err
	}
	return credentials, nil
}

// Save 将凭据写入系统凭据库、回读验证后清除历史明文文件。
func (s *CredentialStore) Save(credentials Credentials) error {
	credentialStoreMu.Lock()
	defer credentialStoreMu.Unlock()
	lock, err := s.acquireLock()
	if err != nil {
		return err
	}
	defer lock.Unlock()
	if err := s.preflightLocked(); err != nil {
		return s.unavailableWithLegacy(err)
	}
	if err := s.saveVerifiedLocked(credentials); err != nil {
		return err
	}
	return s.removeLegacyLocked()
}

func (s *CredentialStore) saveVerifiedLocked(credentials Credentials) error {
	if credentials.DeviceID == "" || credentials.RefreshToken == "" {
		return errors.New("credentials are incomplete")
	}
	encoded, err := json.Marshal(credentials)
	if err != nil {
		return fmt.Errorf("encode credentials: %w", err)
	}
	if err := s.backend().Set(s.service(), s.account(), string(encoded)); err != nil {
		return s.unavailableWithLegacy(err)
	}
	readback, err := s.backend().Get(s.service(), s.account())
	if err != nil {
		return fmt.Errorf("verify system credential store write: %w", s.unavailableWithLegacy(err))
	}
	if readback != string(encoded) {
		_ = s.backend().Delete(s.service(), s.account())
		return errors.New("verify system credential store write: read-back mismatch")
	}
	return nil
}

// Preflight 检查 keyring 可用性，不创建任何 keyring 条目。
func (s *CredentialStore) Preflight() error {
	credentialStoreMu.Lock()
	defer credentialStoreMu.Unlock()
	lock, err := s.acquireLock()
	if err != nil {
		return err
	}
	defer lock.Unlock()
	if err := s.preflightLocked(); err != nil {
		return s.unavailableWithLegacy(err)
	}
	return nil
}

func (s *CredentialStore) preflightLocked() error {
	return s.backend().Probe(s.service(), credentialProbeAccount)
}

func credentialProbeResult(err error) error {
	if err == nil || errors.Is(err, ErrSecretNotFound) {
		return nil
	}
	return err
}

// Exists 报告是否已配对；keyring 不可用时返回错误，不会假报未配对。
func (s *CredentialStore) Exists() (bool, error) {
	_, err := s.Load()
	if errors.Is(err, ErrNoCredentials) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// Clear 删除系统凭据与任何残留的旧明文文件。
func (s *CredentialStore) Clear() error {
	credentialStoreMu.Lock()
	defer credentialStoreMu.Unlock()
	lock, err := s.acquireLock()
	if err != nil {
		return err
	}
	defer lock.Unlock()
	if err := s.preflightLocked(); err != nil {
		return s.unavailableWithLegacy(err)
	}
	// Remove the legacy file before deleting the keyring entry. If deletion of
	// the plaintext file fails, keep the secure entry so a later Load cannot
	// mistake the leftover file for an unmigrated credential and resurrect it.
	if err := s.removeLegacyLocked(); err != nil {
		return err
	}
	if err := s.backend().Delete(s.service(), s.account()); err != nil && !errors.Is(err, ErrSecretNotFound) {
		return s.unavailableWithLegacy(err)
	}
	return nil
}

// Location 描述系统凭据库位置，不包含秘密值。
func (s *CredentialStore) Location() string {
	return s.backend().Location(s.service(), s.account())
}

// String and GoString report the store location without formatting backend fields.
func (s *CredentialStore) String() string {
	return fmt.Sprintf("CredentialStore{Location:%q, LegacyPath:%q}", s.Location(), s.legacyPath())
}

func (s *CredentialStore) GoString() string { return s.String() }

// LegacyFilePath 返回仅用于迁移的旧凭据文件路径。
func (s *CredentialStore) LegacyFilePath() string { return s.legacyPath() }

func (s *CredentialStore) service() string {
	if s.Service != "" {
		return s.Service
	}
	return DefaultCredentialService
}

func (s *CredentialStore) account() string {
	if s.Account != "" {
		return s.Account
	}
	return DefaultCredentialAccount
}

func (s *CredentialStore) backend() SecretBackend {
	if s.Backend != nil {
		return s.Backend
	}
	return osSecretBackend{}
}

func (s *CredentialStore) legacyPath() string {
	if s.LegacyPath != "" {
		return s.LegacyPath
	}
	return DefaultCredentialPath()
}

func (s *CredentialStore) removeLegacyLocked() error {
	remove := s.removeFile
	if remove == nil {
		remove = os.Remove
	}
	if err := remove(s.legacyPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("system credential is stored, but legacy plaintext file remains at %s; remove it: %w", s.legacyPath(), err)
	}
	return nil
}

func (s *CredentialStore) acquireLock() (*dirlock.Lock, error) {
	stateDir, err := filepath.Abs(filepath.Dir(s.legacyPath()))
	if err != nil {
		return nil, fmt.Errorf("resolve credential state directory: %w", err)
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, fmt.Errorf("create credential state directory: %w", err)
	}
	lockTarget := filepath.Join(stateDir, ".credential-store-lock-target")
	lockID := s.service() + "\x00" + s.account()
	return dirlock.Acquire(stateDir, lockID, lockTarget)
}

func (s *CredentialStore) unavailableWithLegacy(cause error) error {
	_, statErr := os.Stat(s.legacyPath())
	return wrapUnavailableError(s.legacyPath(), statErr == nil, cause)
}

func parseCredentials(content []byte, source string) (Credentials, error) {
	var credentials Credentials
	if err := json.Unmarshal(content, &credentials); err != nil {
		return Credentials{}, fmt.Errorf("parse credentials from %s: %w", source, err)
	}
	if credentials.DeviceID == "" || credentials.RefreshToken == "" {
		return Credentials{}, fmt.Errorf("credentials from %s are incomplete", source)
	}
	return credentials, nil
}

// stripBOM 兼容 Windows 编辑器写入历史 device.json 时添加的 UTF-8 BOM。
func stripBOM(content []byte) []byte {
	if len(content) >= 3 && content[0] == 0xEF && content[1] == 0xBB && content[2] == 0xBF {
		return content[3:]
	}
	return content
}

// machineFingerprint 生成带随机后缀的设备指纹，不使用稳定硬件序列号。
func machineFingerprint(hostname, goos, goarch string) (string, error) {
	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		return "", fmt.Errorf("fingerprint nonce: %w", err)
	}
	material := fmt.Sprintf("%s|%s|%s|%s", hostname, goos, goarch, hex.EncodeToString(suffix))
	sum := sha256.Sum256([]byte(material))
	return hex.EncodeToString(sum[:]), nil
}

const protocolVersion = 1

// DaemonVersion 由入口 main 根据 ldflags 写入。
var DaemonVersion string

func EffectiveDaemonVersion() string {
	if version := strings.TrimSpace(DaemonVersion); version != "" {
		return version
	}
	return "dev"
}
