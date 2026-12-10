// 唯一职责：校验参数并安全转发托盘菜单动作到现有 daemon / 系统启动器入口。
package tray

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

// Launcher 抽象打开外部浏览器与本地目录，以便单测注入替身。
type Launcher interface {
	OpenURL(rawURL string) error
	OpenDirectory(dirPath string) error
}

// OSLauncher 调用操作系统原生工具打开白名单 URL 与本地目录，绝不经过 shell。
type OSLauncher struct{}

// OpenURL 校验并打开 HTTP/HTTPS URL。
func (OSLauncher) OpenURL(rawURL string) error {
	clean, err := ValidateHTTPURL(rawURL)
	if err != nil {
		return err
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", clean)
	case "linux":
		cmd = exec.Command("xdg-open", clean)
	default:
		return fmt.Errorf("opening URL is not supported on %s", runtime.GOOS)
	}
	return startDetached(cmd)
}

// OpenDirectory 校验目录存在并打开系统文件管理器。
func (OSLauncher) OpenDirectory(dirPath string) error {
	clean, err := ValidateExistingDir(dirPath)
	if err != nil {
		return err
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("explorer.exe", clean)
	case "linux":
		cmd = exec.Command("xdg-open", clean)
	default:
		return fmt.Errorf("opening directory is not supported on %s", runtime.GOOS)
	}
	return startDetached(cmd)
}

func startDetached(cmd *exec.Cmd) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		_ = cmd.Wait()
	}()
	return nil
}

// ValidateHTTPURL 仅接受无控制字符的 http:// 或 https:// 网址，防止命令或协议注入。
func ValidateHTTPURL(rawURL string) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", errors.New("URL 不能为空")
	}
	if strings.ContainsAny(trimmed, "\r\n\x00") {
		return "", errors.New("URL 包含非法控制字符")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("解析 URL 失败：%w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", fmt.Errorf("不支持的 URL 协议：%s", parsed.Scheme)
	}
	if parsed.Host == "" {
		return "", errors.New("URL 缺少主机名")
	}
	return parsed.String(), nil
}

// BuildWebDevicesURL 校验云端根地址并构造 Web 设备管理页 URL。
func BuildWebDevicesURL(serverURL string) (string, error) {
	clean, err := ValidateHTTPURL(serverURL)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(clean, "/") + WebDevicesPath, nil
}

// ValidateExistingDir 检查路径规范化后确为存在的本地目录。
func ValidateExistingDir(dirPath string) (string, error) {
	trimmed := strings.TrimSpace(dirPath)
	if trimmed == "" {
		return "", errors.New("目录路径不能为空")
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return "", fmt.Errorf("解析目录路径失败：%w", err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("读取目录失败：%w", err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("目标路径不是目录：%s", abs)
	}
	return abs, nil
}

// ControllerConfig 装配托盘控制器所需的权威状态、启动器、同步与退出入口。
type ControllerConfig struct {
	Hub           *StateHub
	Launcher      Launcher
	RunCtx        context.Context
	RunSync       func(ctx context.Context) error
	OpenDashboard func() error
	OnQuit        func()
}

// Controller 处理用户从托盘触发的全部操作，严禁创建旁路状态。
type Controller struct {
	hub           *StateHub
	launcher      Launcher
	runCtx        context.Context
	runSync       func(ctx context.Context) error
	openDashboard func() error
	onQuit        func()

	syncMu sync.Mutex
	syncWg sync.WaitGroup
	active bool
}

// NewController 创建托盘动作控制器。
func NewController(cfg ControllerConfig) *Controller {
	launcher := cfg.Launcher
	if launcher == nil {
		launcher = OSLauncher{}
	}
	runCtx := cfg.RunCtx
	if runCtx == nil {
		runCtx = context.Background()
	}
	return &Controller{
		hub:           cfg.Hub,
		launcher:      launcher,
		runCtx:        runCtx,
		runSync:       cfg.RunSync,
		openDashboard: cfg.OpenDashboard,
		onQuit:        cfg.OnQuit,
	}
}

// HandleMenuAction 路由已授权启用的托盘菜单动作。
func (c *Controller) HandleMenuAction(item MenuItem) error {
	if !item.Enabled {
		return errors.New("该菜单项当前不可用")
	}
	snap := c.hub.Snapshot()
	switch item.Action {
	case ActionOpenDashboard:
		if c.openDashboard != nil {
			return c.openDashboard()
		}
		target, err := ValidateHTTPURL(snap.DashboardURL)
		if err != nil {
			return err
		}
		return c.launcher.OpenURL(target)
	case ActionOpenWebDevices:
		target, err := BuildWebDevicesURL(snap.ServerURL)
		if err != nil {
			return err
		}
		return c.launcher.OpenURL(target)
	case ActionOpenReleases:
		target, err := ValidateHTTPURL(ReleaseDownloadURL)
		if err != nil {
			return err
		}
		return c.launcher.OpenURL(target)
	case ActionOpenBindingDir:
		cleanDir, err := ValidateExistingDir(item.Arg)
		if err != nil {
			return err
		}
		return c.launcher.OpenDirectory(cleanDir)
	case ActionOpenStateDir:
		target := item.Arg
		if target == "" {
			target = snap.StateDir
		}
		cleanDir, err := ValidateExistingDir(target)
		if err != nil {
			return err
		}
		return c.launcher.OpenDirectory(cleanDir)
	case ActionSyncNow:
		return c.triggerSyncNow()
	case ActionQuit:
		if c.onQuit != nil {
			c.onQuit()
		}
		return nil
	default:
		return fmt.Errorf("未知菜单动作：%s", item.Action)
	}
}

func (c *Controller) triggerSyncNow() error {
	if c.runSync == nil {
		return errors.New("当前未启用同步触发入口")
	}
	c.syncMu.Lock()
	if c.active {
		c.syncMu.Unlock()
		return errors.New("同步正在进行中，请稍候")
	}
	c.active = true
	c.syncMu.Unlock()

	c.hub.SetSyncing(true, "正在触发立即同步…")
	c.syncWg.Add(1)
	go func() {
		defer c.syncWg.Done()
		defer func() {
			c.syncMu.Lock()
			c.active = false
			c.syncMu.Unlock()
		}()
		err := c.runSync(c.runCtx)
		if err != nil {
			c.hub.SetSyncing(false, "同步触发失败："+err.Error())
		} else {
			// 返回只说明触发请求已发出；完成/失败由 Client observer 投影。
			c.hub.SetSyncing(false, "同步请求已发出，等待云端处理")
		}
		c.hub.RefreshFromSources()
	}()
	return nil
}

// WaitSync 等待托盘发起的在途同步完成。
func (c *Controller) WaitSync() {
	c.syncWg.Wait()
}
