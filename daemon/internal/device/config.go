package device

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// Config 是 daemon 的本地配置（design §4.3）。
//
// 与凭据分开存：配置是"用户怎么想用它"（绑定目录、同步档位），
// 凭据是"怎么证明自己是谁"。放在一个文件里会让"改一个设置"和
// "重写一份凭据"产生同一次写盘，任一步失败都会波及另一半。
type Config struct {
	// ServerURL 是云端根地址。
	ServerURL string `json:"serverUrl"`
	// Bindings 是 workspace → 本地目录的绑定。
	Bindings []Binding `json:"bindings"`
	// AutoSync 是同步档位（L1 手动 / L2 自动）。
	AutoSync bool `json:"autoSync"`
}

// Binding 是一条目录绑定。
type Binding struct {
	ProjectID  int    `json:"projectId"`
	LocalPath  string `json:"localPath"`
	DeviceName string `json:"deviceName,omitempty"`
}

// DefaultConfigPath 返回配置文件的默认位置（与凭据同目录）。
func DefaultConfigPath() string {
	return filepath.Join(filepath.Dir(DefaultCredentialPath()), "config.json")
}

// LoadConfig 读取配置；文件不存在时返回带默认值的空配置。
//
// 不存在不是错误：首次运行本来就没有配置，调用方应当能用默认值起来。
func LoadConfig(path string) (Config, error) {
	if path == "" {
		path = DefaultConfigPath()
	}
	content, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Config{}, nil
		}
		return Config{}, fmt.Errorf("read config %s: %w", path, err)
	}
	var config Config
	if err := json.Unmarshal(stripBOM(content), &config); err != nil {
		return Config{}, fmt.Errorf("parse config %s: %w", path, err)
	}
	return config, nil
}

// SaveConfig 原子写入配置。
func SaveConfig(path string, config Config) error {
	if path == "" {
		path = DefaultConfigPath()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}
	content, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return fmt.Errorf("encode config: %w", err)
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".config-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp config: %w", err)
	}
	tempName := temp.Name()
	if _, err := temp.Write(content); err != nil {
		temp.Close()
		os.Remove(tempName)
		return fmt.Errorf("write temp config: %w", err)
	}
	if err := temp.Close(); err != nil {
		os.Remove(tempName)
		return fmt.Errorf("close temp config: %w", err)
	}
	if err := os.Rename(tempName, path); err != nil {
		os.Remove(tempName)
		return fmt.Errorf("rename config: %w", err)
	}
	return nil
}
