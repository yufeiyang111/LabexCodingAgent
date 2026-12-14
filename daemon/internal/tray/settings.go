// 唯一职责：设置页需要的自启、存储位置、占用统计与清理。
//
// 存储位置只写注册表并提示重启，不热切换：状态目录决定 IPC 管道名与 runtime 锁路径，
// 运行中修改会让正在跑的 service 失联。journal 只显示占用、不提供删除：
// 它是回滚依据，删了会丢回滚能力并可能破坏同步位置。
package tray

import (
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
)

// 状态目录里的分项目录名（设计 §7.1）。
const (
	journalDirName   = "journal"
	uiProfileDirName = "ui-profile"
	locksDirName     = "locks"
	// uiCacheLockFile 存在表示仍有窗口占用 WebView2 缓存，此时不能删。
	uiCacheLockFile = "EBWebView/lockfile"
)

// 清理目标与范围（协议常量，界面与 handler 共用同一套取值）。
const (
	cleanTargetStats   = "stats"
	cleanTargetUICache = "ui-cache"
	cleanTargetJournal = "journal"
	cleanScopeAll      = "all"
	cleanScope30d      = "30d"
	cleanScope90d      = "90d"
)

// StorageEntry 是单个分项的占用。
type StorageEntry struct {
	Bytes int64 `json:"bytes"`
	Files int   `json:"files"`
}

// StorageUsage 是状态目录总占用与四个分项。
type StorageUsage struct {
	TotalBytes int64        `json:"totalBytes"`
	TotalFiles int          `json:"totalFiles"`
	Journal    StorageEntry `json:"journal"`
	Stats      StorageEntry `json:"stats"`
	UIProfile  StorageEntry `json:"uiProfile"`
	Locks      StorageEntry `json:"locks"`
}

// SettingsSnapshot 是 GET /api/settings 的响应。
type SettingsSnapshot struct {
	StateDir                 string       `json:"stateDir"`
	AutoStart                bool         `json:"autoStart"`
	AutoStartSupported       bool         `json:"autoStartSupported"`
	StateDirSupported        bool         `json:"stateDirSupported"`
	ProjectStorageDir        string       `json:"projectStorageDir"`
	DefaultProjectStorageDir string       `json:"defaultProjectStorageDir"`
	ProjectStorageIsDefault  bool         `json:"projectStorageIsDefault"`
	Usage                    StorageUsage `json:"usage"`
}

// SettingsUpdate 是 POST /api/settings 的请求体；nil 字段表示不改。
type SettingsUpdate struct {
	AutoStart         *bool   `json:"autoStart,omitempty"`
	StateDir          *string `json:"stateDir,omitempty"`
	ProjectStorageDir *string `json:"projectStorageDir,omitempty"`
}

// SettingsUpdateResult 是写设置的结果；改存储位置必须提示重启。
type SettingsUpdateResult struct {
	AutoStart               bool   `json:"autoStart"`
	StateDir                string `json:"stateDir"`
	PendingStateDir         string `json:"pendingStateDir,omitempty"`
	RestartRequired         bool   `json:"restartRequired"`
	ProjectStorageDir       string `json:"projectStorageDir"`
	ProjectStorageIsDefault bool   `json:"projectStorageIsDefault"`
	Message                 string `json:"message,omitempty"`
}

// StorageCleanRequest 是 POST /api/storage/clean 的请求体。
type StorageCleanRequest struct {
	Target string `json:"target"`
	Scope  string `json:"scope,omitempty"`
}

// StorageCleanResult 是清理结果，带重新统计的占用供界面刷新。
type StorageCleanResult struct {
	Target       string       `json:"target"`
	Scope        string       `json:"scope,omitempty"`
	RemovedRows  int64        `json:"removedRows,omitempty"`
	RemovedBytes int64        `json:"removedBytes,omitempty"`
	Usage        StorageUsage `json:"usage"`
}

// settingsRegistryBackend 是注册表读写的唯一出口：生产用平台实现，测试替换为内存替身。
type settingsRegistryBackend interface {
	readAutoStart() (bool, error)
	writeAutoStart(enabled bool) error
	writeStateDir(dir string) error
}

var settingsRegistry settingsRegistryBackend = platformSettingsRegistry{}

// MeasureStorageUsage 统计状态目录总占用与四个分项；缺失的分项如实返回 0。
func MeasureStorageUsage(stateDir string) (StorageUsage, error) {
	usage := StorageUsage{}
	if strings.TrimSpace(stateDir) == "" {
		return usage, nil
	}
	total, err := measurePath(stateDir)
	if err != nil {
		return StorageUsage{}, err
	}
	usage.TotalBytes, usage.TotalFiles = total.Bytes, total.Files
	if usage.Journal, err = measurePath(filepath.Join(stateDir, journalDirName)); err != nil {
		return StorageUsage{}, err
	}
	if usage.Stats, err = measureStatsFiles(stateDir); err != nil {
		return StorageUsage{}, err
	}
	if usage.UIProfile, err = measurePath(filepath.Join(stateDir, uiProfileDirName)); err != nil {
		return StorageUsage{}, err
	}
	if usage.Locks, err = measurePath(filepath.Join(stateDir, locksDirName)); err != nil {
		return StorageUsage{}, err
	}
	return usage, nil
}

// ReadSettings 读取当前设置与占用。
func ReadSettings(stateDir string) (SettingsSnapshot, error) {
	usage, err := MeasureStorageUsage(stateDir)
	if err != nil {
		log.Printf("[settings] 统计存储占用失败：%v", err)
		return SettingsSnapshot{}, &ActionError{StatusCode: http.StatusInternalServerError, Code: "settings_failed", Message: "读取存储占用失败"}
	}
	autoStart, err := settingsRegistry.readAutoStart()
	if err != nil {
		log.Printf("[settings] 读取开机自启失败：%v", err)
		return SettingsSnapshot{}, &ActionError{StatusCode: http.StatusInternalServerError, Code: "settings_failed", Message: "读取开机自启状态失败"}
	}
	cfg, cfgErr := device.LoadConfig(configPathForStateDir(stateDir))
	if cfgErr != nil {
		log.Printf("[settings] 读取配置文件失败：%v", cfgErr)
		return SettingsSnapshot{}, &ActionError{StatusCode: http.StatusInternalServerError, Code: "settings_failed", Message: "读取项目存储设置失败"}
	}
	defaultProjDir := device.DefaultProjectStorageDir(stateDir)
	effectiveProjDir := device.ResolveProjectStorageDir(stateDir, cfg)
	return SettingsSnapshot{
		StateDir:                 stateDir,
		AutoStart:                autoStart,
		AutoStartSupported:       autoStartSupported,
		StateDirSupported:        stateDirSupported,
		ProjectStorageDir:        effectiveProjDir,
		DefaultProjectStorageDir: defaultProjDir,
		ProjectStorageIsDefault:  strings.TrimSpace(cfg.ProjectStorageDir) == "",
		Usage:                    usage,
	}, nil
}

// ApplySettings 写自启、状态存储位置或云端项目存储位置（仅写 config.json，不写注册表）。
func ApplySettings(stateDir string, update SettingsUpdate) (SettingsUpdateResult, error) {
	if update.AutoStart == nil && update.StateDir == nil && update.ProjectStorageDir == nil {
		return SettingsUpdateResult{}, &ActionError{StatusCode: http.StatusBadRequest, Code: "invalid_request", Message: "设置请求必须至少包含一项"}
	}
	result := SettingsUpdateResult{StateDir: stateDir}

	autoStart, err := settingsRegistry.readAutoStart()
	if err != nil {
		log.Printf("[settings] 读取开机自启失败：%v", err)
		return SettingsUpdateResult{}, &ActionError{StatusCode: http.StatusInternalServerError, Code: "settings_failed", Message: "读取开机自启状态失败"}
	}
	if update.AutoStart != nil {
		if !autoStartSupported {
			return SettingsUpdateResult{}, &ActionError{StatusCode: http.StatusBadRequest, Code: "unsupported_platform", Message: "当前平台不支持开机自启"}
		}
		if err := settingsRegistry.writeAutoStart(*update.AutoStart); err != nil {
			log.Printf("[settings] 写开机自启失败：%v", err)
			return SettingsUpdateResult{}, &ActionError{StatusCode: http.StatusInternalServerError, Code: "settings_failed", Message: "写入开机自启失败"}
		}
		autoStart = *update.AutoStart
	}
	result.AutoStart = autoStart

	cfgPath := configPathForStateDir(stateDir)
	cfg, cfgErr := device.LoadConfig(cfgPath)
	if cfgErr != nil {
		log.Printf("[settings] 读取配置失败：%v", cfgErr)
		return SettingsUpdateResult{}, &ActionError{StatusCode: http.StatusInternalServerError, Code: "settings_failed", Message: "读取配置失败"}
	}
	if update.ProjectStorageDir != nil {
		validated, valErr := validateProjectStorageDir(*update.ProjectStorageDir)
		if valErr != nil {
			return SettingsUpdateResult{}, valErr
		}
		cfg.ProjectStorageDir = validated
		if saveErr := device.SaveConfig(cfgPath, cfg); saveErr != nil {
			log.Printf("[settings] 写入项目存储位置失败：%v", saveErr)
			return SettingsUpdateResult{}, &ActionError{StatusCode: http.StatusInternalServerError, Code: "settings_failed", Message: "写入项目存储位置失败"}
		}
		result.Message = "云端项目存储位置已更新，仅影响之后的下载，不会迁移已下载项目"
	}
	result.ProjectStorageDir = device.ResolveProjectStorageDir(stateDir, cfg)
	result.ProjectStorageIsDefault = strings.TrimSpace(cfg.ProjectStorageDir) == ""

	if update.StateDir != nil {
		dir := strings.TrimSpace(*update.StateDir)
		if !filepath.IsAbs(dir) {
			return SettingsUpdateResult{}, &ActionError{StatusCode: http.StatusBadRequest, Code: "invalid_request", Message: "存储位置必须是绝对路径"}
		}
		if !stateDirSupported {
			return SettingsUpdateResult{}, &ActionError{StatusCode: http.StatusBadRequest, Code: "unsupported_platform", Message: "当前平台不支持修改存储位置"}
		}
		cleaned := filepath.Clean(dir)
		if err := settingsRegistry.writeStateDir(cleaned); err != nil {
			log.Printf("[settings] 写存储位置失败：%v", err)
			return SettingsUpdateResult{}, &ActionError{StatusCode: http.StatusInternalServerError, Code: "settings_failed", Message: "写入存储位置失败"}
		}
		result.PendingStateDir = cleaned
		result.RestartRequired = true
		result.Message = "存储位置已写入，重启后台服务后生效"
	}
	return result, nil
}

func configPathForStateDir(stateDir string) string {
	if strings.TrimSpace(stateDir) != "" {
		return filepath.Join(stateDir, "config.json")
	}
	return device.DefaultConfigPath()
}

func validateProjectStorageDir(raw string) (string, *ActionError) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if strings.ContainsAny(trimmed, "\r\n\x00") {
		return "", &ActionError{StatusCode: http.StatusBadRequest, Code: "invalid_request", Message: "路径包含非法控制字符"}
	}
	for _, seg := range strings.FieldsFunc(trimmed, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return "", &ActionError{StatusCode: http.StatusBadRequest, Code: "invalid_request", Message: "项目存储路径不得包含 .."}
		}
	}
	if !filepath.IsAbs(trimmed) {
		return "", &ActionError{StatusCode: http.StatusBadRequest, Code: "invalid_request", Message: "项目存储位置必须是绝对路径"}
	}
	return filepath.Clean(trimmed), nil
}

// CleanStorage 清理统计历史或 UI 缓存，并返回重新统计的占用。
func CleanStorage(stateDir string, stats *StatsStore, req StorageCleanRequest) (StorageCleanResult, error) {
	switch req.Target {
	case cleanTargetStats:
		return cleanStatsHistory(stateDir, stats, req)
	case cleanTargetUICache:
		return cleanUICache(stateDir)
	case cleanTargetJournal:
		return StorageCleanResult{}, &ActionError{StatusCode: http.StatusBadRequest, Code: "unsupported_target",
			Message: "journal 是回滚依据与同步位置，不提供清理"}
	default:
		return StorageCleanResult{}, &ActionError{StatusCode: http.StatusBadRequest, Code: "unsupported_target", Message: "不支持的清理目标"}
	}
}

func cleanStatsHistory(stateDir string, stats *StatsStore, req StorageCleanRequest) (StorageCleanResult, error) {
	var cutoff time.Time
	switch req.Scope {
	case cleanScopeAll:
	case cleanScope30d:
		cutoff = time.Now().Add(-30 * 24 * time.Hour)
	case cleanScope90d:
		cutoff = time.Now().Add(-90 * 24 * time.Hour)
	default:
		return StorageCleanResult{}, &ActionError{StatusCode: http.StatusBadRequest, Code: "invalid_request",
			Message: "清理范围必须是 all / 30d / 90d"}
	}
	if stats == nil {
		return StorageCleanResult{}, &ActionError{StatusCode: http.StatusServiceUnavailable, Code: "stats_unavailable", Message: "统计库不可用"}
	}

	var (
		removed int64
		err     error
	)
	if req.Scope == cleanScopeAll {
		removed, err = stats.DeleteAll()
	} else {
		removed, err = stats.DeleteBefore(cutoff)
	}
	if err != nil {
		log.Printf("[settings] 清理统计历史失败：%v", err)
		return StorageCleanResult{}, &ActionError{StatusCode: http.StatusInternalServerError, Code: "clean_failed", Message: "清理统计历史失败"}
	}
	usage, err := MeasureStorageUsage(stateDir)
	if err != nil {
		log.Printf("[settings] 清理后统计占用失败：%v", err)
		return StorageCleanResult{}, &ActionError{StatusCode: http.StatusInternalServerError, Code: "clean_failed", Message: "清理后统计占用失败"}
	}
	return StorageCleanResult{Target: req.Target, Scope: req.Scope, RemovedRows: removed, Usage: usage}, nil
}

func cleanUICache(stateDir string) (StorageCleanResult, error) {
	profileDir := filepath.Join(stateDir, uiProfileDirName)
	if _, err := os.Stat(filepath.Join(profileDir, filepath.FromSlash(uiCacheLockFile))); err == nil {
		return StorageCleanResult{}, &ActionError{StatusCode: http.StatusConflict, Code: "ui_cache_busy",
			Message: "UI 缓存正被窗口占用，请先关闭所有窗口后重试"}
	} else if !os.IsNotExist(err) {
		log.Printf("[settings] 检查 UI 缓存占用失败：%v", err)
		return StorageCleanResult{}, &ActionError{StatusCode: http.StatusInternalServerError, Code: "clean_failed", Message: "检查 UI 缓存占用失败"}
	}

	before, err := measurePath(profileDir)
	if err != nil {
		log.Printf("[settings] 统计 UI 缓存占用失败：%v", err)
		return StorageCleanResult{}, &ActionError{StatusCode: http.StatusInternalServerError, Code: "clean_failed", Message: "统计 UI 缓存占用失败"}
	}
	if err := os.RemoveAll(profileDir); err != nil {
		log.Printf("[settings] 删除 UI 缓存失败：%v", err)
		return StorageCleanResult{}, &ActionError{StatusCode: http.StatusInternalServerError, Code: "clean_failed", Message: "删除 UI 缓存失败"}
	}
	usage, err := MeasureStorageUsage(stateDir)
	if err != nil {
		log.Printf("[settings] 清理后统计占用失败：%v", err)
		return StorageCleanResult{}, &ActionError{StatusCode: http.StatusInternalServerError, Code: "clean_failed", Message: "清理后统计占用失败"}
	}
	return StorageCleanResult{Target: cleanTargetUICache, RemovedBytes: before.Bytes, Usage: usage}, nil
}

// measurePath 统计目录（或单文件）的字节数与文件数；不存在时返回 0。
func measurePath(path string) (StorageEntry, error) {
	entry := StorageEntry{}
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return entry, nil
		}
		return entry, err
	}
	if !info.IsDir() {
		entry.Bytes = info.Size()
		entry.Files = 1
		return entry, nil
	}
	err = filepath.WalkDir(path, func(_ string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			// 目录正在被清理或被占用时跳过单个条目，不让整个占用统计失败。
			log.Printf("[settings] 跳过无法读取的条目：%v", walkErr)
			return nil
		}
		if d.IsDir() {
			return nil
		}
		fileInfo, statErr := d.Info()
		if statErr != nil {
			log.Printf("[settings] 跳过无法读取的文件：%v", statErr)
			return nil
		}
		entry.Bytes += fileInfo.Size()
		entry.Files++
		return nil
	})
	return entry, err
}

// measureStatsFiles 统计库占用含 WAL 与 SHM 附属文件。
func measureStatsFiles(stateDir string) (StorageEntry, error) {
	entry := StorageEntry{}
	for _, name := range []string{StatsDBFileName, StatsDBFileName + "-wal", StatsDBFileName + "-shm"} {
		info, err := os.Stat(filepath.Join(stateDir, name))
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return entry, err
		}
		entry.Bytes += info.Size()
		entry.Files++
	}
	return entry, nil
}
