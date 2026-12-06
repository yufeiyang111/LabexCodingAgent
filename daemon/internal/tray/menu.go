// 唯一职责：根据权威状态快照构造平台无关的托盘菜单树与系统 Tooltip。
package tray

import (
	"fmt"
	"strings"
	"unicode/utf16"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
)

// ActionID 标识托盘菜单触发的固定操作枚举。
type ActionID string

const (
	ActionNone           ActionID = ""
	ActionOpenDashboard  ActionID = "open_dashboard"
	ActionSyncNow        ActionID = "sync_now"
	ActionOpenBindingDir ActionID = "open_binding_dir"
	ActionOpenStateDir   ActionID = "open_state_dir"
	ActionOpenWebDevices ActionID = "open_web_devices"
	ActionOpenReleases   ActionID = "open_releases"
	ActionQuit           ActionID = "quit"
)

// MenuItem 描述一个菜单节点或分隔符。
type MenuItem struct {
	ID        int
	Action    ActionID
	Label     string
	Enabled   bool
	Separator bool
	Arg       string
	Children  []MenuItem
}

// MenuModel 包含托盘提示文本、菜单条目与命令 ID 索引。
type MenuModel struct {
	Tooltip string
	Items   []MenuItem
	byID    map[int]MenuItem
}

// FindByID 按命令 ID 查找可触发菜单项（含子菜单条目）。
func (m MenuModel) FindByID(id int) (MenuItem, bool) {
	item, ok := m.byID[id]
	return item, ok
}

// BuildMenuModel 从只读状态快照构建完整托盘菜单模型。
func BuildMenuModel(snap Snapshot) MenuModel {
	nextID := trayCommandIDBase
	byID := make(map[int]MenuItem, 16)
	alloc := func(item MenuItem) MenuItem {
		if !item.Separator {
			item.ID = nextID
			nextID++
			if item.Action != ActionNone && len(item.Children) == 0 {
				byID[item.ID] = item
			}
		}
		return item
	}

	statusTitle := fmt.Sprintf("LabexAgent · %s", fallbackText(snap.ConnectionLabel, "连接中"))
	summaryText := buildSummaryLabel(snap)
	versionText := fmt.Sprintf("版本 %s · 查看发布页", fallbackText(snap.DaemonVersion, "dev"))
	syncEnabled := snap.ConnectionState == device.StateConnected && len(snap.Bindings) > 0 && !snap.Syncing
	syncLabel := "立即同步"
	if snap.Syncing {
		syncLabel = "正在同步…"
	}
	_, webURLErr := ValidateHTTPURL(snap.ServerURL)

	items := []MenuItem{
		alloc(MenuItem{Label: statusTitle, Enabled: false}),
		alloc(MenuItem{Label: summaryText, Enabled: false}),
		{Separator: true},
		alloc(MenuItem{
			Action:  ActionOpenDashboard,
			Label:   "打开状态面板",
			Enabled: snap.DashboardURL != "",
		}),
		alloc(MenuItem{
			Action:  ActionSyncNow,
			Label:   syncLabel,
			Enabled: syncEnabled,
		}),
		buildBindingsMenuItem(snap, alloc),
		alloc(MenuItem{
			Action:  ActionOpenStateDir,
			Label:   "打开数据与日志目录",
			Enabled: strings.TrimSpace(snap.StateDir) != "",
			Arg:     snap.StateDir,
		}),
		{Separator: true},
		alloc(MenuItem{
			Action:  ActionOpenWebDevices,
			Label:   "打开网页设备管理",
			Enabled: webURLErr == nil,
		}),
		alloc(MenuItem{
			Label:   "规则文件（D2 尚未启用）",
			Enabled: false,
		}),
		alloc(MenuItem{
			Action:  ActionOpenReleases,
			Label:   versionText,
			Enabled: true,
		}),
		{Separator: true},
		alloc(MenuItem{
			Action:  ActionQuit,
			Label:   "退出",
			Enabled: true,
		}),
	}

	return MenuModel{
		Tooltip: tooltipForSnapshot(snap),
		Items:   items,
		byID:    byID,
	}
}

func buildBindingsMenuItem(snap Snapshot, alloc func(MenuItem) MenuItem) MenuItem {
	switch len(snap.Bindings) {
	case 0:
		return alloc(MenuItem{
			Action:  ActionOpenBindingDir,
			Label:   "打开工作目录（未绑定）",
			Enabled: false,
		})
	case 1:
		b := snap.Bindings[0]
		return alloc(MenuItem{
			Action:  ActionOpenBindingDir,
			Label:   fmt.Sprintf("打开工作目录（project %d）", b.ProjectID),
			Enabled: strings.TrimSpace(b.LocalPath) != "",
			Arg:     b.LocalPath,
		})
	default:
		children := make([]MenuItem, 0, len(snap.Bindings))
		for _, b := range snap.Bindings {
			children = append(children, alloc(MenuItem{
				Action:  ActionOpenBindingDir,
				Label:   fmt.Sprintf("project %d → %s", b.ProjectID, b.LocalPath),
				Enabled: strings.TrimSpace(b.LocalPath) != "",
				Arg:     b.LocalPath,
			}))
		}
		return alloc(MenuItem{
			Action:   ActionOpenBindingDir,
			Label:    fmt.Sprintf("打开工作目录（%d 个）", len(children)),
			Enabled:  true,
			Children: children,
		})
	}
}

func buildSummaryLabel(snap Snapshot) string {
	parts := make([]string, 0, 3)
	if name := strings.TrimSpace(snap.DeviceName); name != "" {
		parts = append(parts, name)
	}
	parts = append(parts, fmt.Sprintf("绑定 %d 个目录", len(snap.Bindings)))
	if snap.PendingCount > 0 {
		parts = append(parts, fmt.Sprintf("待办 %d", snap.PendingCount))
	}
	return strings.Join(parts, " · ")
}

func tooltipForSnapshot(snap Snapshot) string {
	base := fmt.Sprintf("LabexAgent - %s", fallbackText(snap.ConnectionLabel, "连接中"))
	if name := strings.TrimSpace(snap.DeviceName); name != "" {
		base = fmt.Sprintf("LabexAgent (%s) - %s", name, fallbackText(snap.ConnectionLabel, "连接中"))
	}
	if detail := strings.TrimSpace(snap.ConnectionDetail); detail != "" && snap.ConnectionState != device.StateConnected {
		base += ": " + detail
	}
	return truncateUTF16Runes(base, maxWin32TooltipRunes)
}

func truncateUTF16Runes(s string, maxUnits int) string {
	if maxUnits <= 0 {
		return ""
	}
	units := 0
	var b strings.Builder
	for _, r := range s {
		cost := len(utf16.Encode([]rune{r}))
		if units+cost > maxUnits {
			break
		}
		b.WriteRune(r)
		units += cost
	}
	return b.String()
}

func fallbackText(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}
