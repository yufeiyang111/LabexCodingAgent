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
	// LocalFolders 是用户手工打开的本地目录，不属于任何云端项目。
	//
	// 它只服务桌面端工作台：同步只遍历 Bindings，本地文件夹绝不进同步路径。
	LocalFolders []LocalFolder `json:"localFolders,omitempty"`
	// AutoSync 是同步档位（L1 手动 / L2 自动）。
	AutoSync bool `json:"autoSync"`
	// ProjectStorageDir 是云端项目下载到本地后的存储根目录（空表示 <stateDir>/projects）。
	ProjectStorageDir string `json:"projectStorageDir,omitempty"`
	// CloudProjects 记录已下载到本地的云端项目映射（键为十进制 projectId）。
	CloudProjects map[string]CloudProjectRecord `json:"cloudProjects,omitempty"`
}

// CloudProjectRecord 记录单个已物化到本地工作区的云端项目与关联本地文件夹。
type CloudProjectRecord struct {
	Dir            string `json:"dir"`
	LocalFolderID  int    `json:"localFolderId"`
	MaterializedAt string `json:"materializedAt"`
}

// DefaultProjectStorageDir 返回云端项目的默认存储目录（<stateDir>/projects）。
func DefaultProjectStorageDir(stateDir string) string {
	dir := stateDir
	if dir == "" {
		dir = DefaultStateDir()
	}
	return filepath.Join(dir, "projects")
}

// ResolveProjectStorageDir 返回当前生效的云端项目存储目录。
func ResolveProjectStorageDir(stateDir string, cfg Config) string {
	if cfg.ProjectStorageDir != "" {
		return cfg.ProjectStorageDir
	}
	return DefaultProjectStorageDir(stateDir)
}

// LocalFolder 是用户手工打开的本地目录。
//
// ID 用负数（从 -1 开始），与云端 binding 的正 projectId 区分开：workspace 接口
// 只认「有根的 id」，同步只遍历正数 id，两边不会互相串。
//
// 用负数 id 而不是「给 workspace 接口加一个任意绝对路径参数」，是为了不让 API 出现
// 「传一个绝对路径就能读盘」的入口：路径安全（SafeRelPath / ResolveTarget）只在已知根
// 的范围内成立，根本身必须来自用户显式登记的列表。
type LocalFolder struct {
	ID int `json:"id"`
	// Path 是目录的绝对路径。
	Path string `json:"path"`
	// Name 默认取目录名。
	Name string `json:"name,omitempty"`
	// LastOpenedAt 是上次打开的 Unix 秒。
	LastOpenedAt int64 `json:"lastOpenedAt"`
}

// Binding 是一条目录绑定。
type Binding struct {
	ProjectID  int    `json:"projectId"`
	LocalPath  string `json:"localPath"`
	DeviceName string `json:"deviceName,omitempty"`
}

// DefaultConfigPath 返回配置文件的默认位置（与旧版状态文件同目录）。
func DefaultConfigPath() string {
	return filepath.Join(DefaultStateDir(), "config.json")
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
