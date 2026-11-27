// Package device 管理 daemon 与云端之间的设备身份与长连接。
//
// 与 internal/sync 的分工：sync 决定"拿到变更后怎么落盘"，device 决定
// "怎么证明自己是谁、怎么保持在线、怎么被通知"。两者不互相引用——
// 连接层不解析业务消息，同步层不知道连接长什么样。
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
)

// Credentials 是配对成功后持久化的设备身份。
//
// RefreshToken 是**唯一能用它换 session ticket 的东西**，只存在本机。
// 按需求 NFR-SEC-04 它应当存进系统凭据库（Windows Credential Manager /
// libsecret）；当前实现存文件 + 0700 权限，理由是：先让链路跑通，
// 而凭据库访问需要平台特定代码（syscall + 各平台 API），属于可独立替换的
// 一层。这个取舍写在 S4 报告的局限里，不隐藏。
type Credentials struct {
	DeviceID     string `json:"deviceId"`
	RefreshToken string `json:"refreshToken"`
	ServerURL    string `json:"serverUrl"`
	// DeviceName 是本机自报的名字，用于设备列表中区分多台机器。
	DeviceName string `json:"deviceName"`
}

// ErrNoCredentials 表示本机还没有配对过。
var ErrNoCredentials = errors.New("device not paired: no credentials on disk")

// CredentialStore 读写本机设备凭据。
type CredentialStore struct {
	// Path 是凭据文件路径；为空时用 DefaultCredentialPath()。
	Path string
}

// DefaultCredentialPath 返回平台默认位置。
//
// Windows 用 %LOCALAPPDATA%，其它平台用 $XDG_CONFIG_HOME 或 ~/.config。
// 放 LOCALAPPDATA 而不是随程序目录走：程序可能装在 Program Files（只读），
// 而凭据必须可写。
func DefaultCredentialPath() string {
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		return filepath.Join(local, "LabexAgent", "device.json")
	}
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "labex-agent", "device.json")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".", ".labex-agent-device.json")
	}
	return filepath.Join(home, ".config", "labex-agent", "device.json")
}

// Load 读取凭据。文件不存在返回 ErrNoCredentials。
func (s *CredentialStore) Load() (Credentials, error) {
	path := s.path()
	content, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Credentials{}, ErrNoCredentials
		}
		return Credentials{}, fmt.Errorf("read credentials %s: %w", path, err)
	}
	var credentials Credentials
	if err := json.Unmarshal(stripBOM(content), &credentials); err != nil {
		return Credentials{}, fmt.Errorf("parse credentials %s: %w", path, err)
	}
	if credentials.DeviceID == "" || credentials.RefreshToken == "" {
		return Credentials{}, fmt.Errorf("credentials %s is incomplete", path)
	}
	return credentials, nil
}

// Save 原子写入凭据。
//
// 先写同目录临时文件再 rename：写到一半断电会留下半个 JSON，
// 而下次启动读到半个 JSON 的后果是"设备需要重新配对"——用户会以为绑定丢了。
func (s *CredentialStore) Save(credentials Credentials) error {
	path := s.path()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create credential dir: %w", err)
	}
	content, err := json.MarshalIndent(credentials, "", "  ")
	if err != nil {
		return fmt.Errorf("encode credentials: %w", err)
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".device-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp credentials: %w", err)
	}
	tempName := temp.Name()
	cleanup := func() {
		temp.Close()
		os.Remove(tempName)
	}
	if _, err := temp.Write(content); err != nil {
		cleanup()
		return fmt.Errorf("write temp credentials: %w", err)
	}
	if err := temp.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("chmod temp credentials: %w", err)
	}
	if err := temp.Close(); err != nil {
		os.Remove(tempName)
		return fmt.Errorf("close temp credentials: %w", err)
	}
	if err := os.Rename(tempName, path); err != nil {
		os.Remove(tempName)
		return fmt.Errorf("rename credentials: %w", err)
	}
	return nil
}

// stripBOM 去掉 UTF-8 BOM。
//
// 这不是"防御性编程"：配置文件有两个来源——daemon 自己写（无 BOM），
// 以及用户/SRE 用编辑器或 PowerShell 手工改（Windows 上常见带 BOM）。
// encoding/json 遇到 BOM 会报 "invalid character 'ï' looking for beginning of value"，
// 而用户看到的是"凭据文件损坏"——一个纯格式问题被报成数据丢失。
func stripBOM(content []byte) []byte {
	if len(content) >= 3 && content[0] == 0xEF && content[1] == 0xBB && content[2] == 0xBF {
		return content[3:]
	}
	return content
}

// Clear 删除本机凭据。设备被吊销或用户主动解绑时调用。
func (s *CredentialStore) Clear() error {
	err := os.Remove(s.path())
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return fmt.Errorf("clear credentials: %w", err)
}

// Exists 判断本机是否已配对。
func (s *CredentialStore) Exists() bool {
	_, err := os.Stat(s.path())
	return err == nil
}

func (s *CredentialStore) path() string {
	if s.Path != "" {
		return s.Path
	}
	return DefaultCredentialPath()
}

// machineFingerprint 生成本机公钥指纹。
//
// 这里不是真的公钥：v1 不上传设备公钥，也没有对每条消息签名（见设计局限）。
// 该字段目前的实际作用是"同一台机器重复配对时，服务端能看出是同一台"。
// 取值是主机名 + 平台 + 一个随机后缀的组合摘要——**故意不用硬件序列号**：
// 那类标识跨重装稳定，等于一个不可撤销的设备追踪符。
func machineFingerprint(hostname, goos, goarch string) (string, error) {
	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		return "", fmt.Errorf("fingerprint nonce: %w", err)
	}
	material := fmt.Sprintf("%s|%s|%s|%s", hostname, goos, goarch, hex.EncodeToString(suffix))
	sum := sha256.Sum256([]byte(material))
	return hex.EncodeToString(sum[:]), nil
}

// protocolVersion 是本 daemon 实现的协议版本，必须与云端 protocol-min/max 相交。
const protocolVersion = 1

// DaemonVersion 由入口 main 根据 -ldflags "-X main.version=..." 写入，
// 用于注册与 WSS auth.hello 自报；未注入时通过 EffectiveDaemonVersion() 返回 "dev"。
var DaemonVersion string

// EffectiveDaemonVersion 返回用于 CLI 输出与云端上报的版本号。
func EffectiveDaemonVersion() string {
	if v := strings.TrimSpace(DaemonVersion); v != "" {
		return v
	}
	return "dev"
}
