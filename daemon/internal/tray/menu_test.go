package tray

import (
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
)

func TestBuildMenuModelReflectsAuthoritativeStatesAndConstraints(t *testing.T) {
	// 1. 未配对状态：禁用立即同步与网页跳转，禁用规则文件，仍允许打开面板/发布页/退出
	unpaired := Snapshot{
		DaemonVersion:   "v1.0.10",
		StateDir:        `C:\Users\alice\AppData\Local\LabexAgent`,
		ConnectionState: ConnectionStateUnpaired,
		ConnectionLabel: "未配对",
		DashboardURL:    "http://127.0.0.1:43210/",
	}
	menu := BuildMenuModel(unpaired)
	assertMenuItem(t, menu, ActionOpenDashboard, true)
	assertMenuItem(t, menu, ActionSyncNow, false)
	assertMenuItem(t, menu, ActionOpenWebDevices, false)
	assertMenuItem(t, menu, ActionOpenStateDir, true)
	assertMenuItem(t, menu, ActionOpenReleases, true)
	assertMenuItem(t, menu, ActionQuit, true)
	assertDisabledRuleMenuEntry(t, menu)

	// 2. 已连接但无绑定：仍然不能触发立即同步
	connectedNoBind := Snapshot{
		DaemonVersion:   "v1.0.10",
		DeviceName:      "WORKSTATION",
		ServerURL:       "https://labex.example.com",
		StateDir:        `C:\Users\alice\AppData\Local\LabexAgent`,
		Paired:          true,
		ConnectionState: device.StateConnected,
		ConnectionLabel: "在线 · 已连接",
		DashboardURL:    "http://127.0.0.1:43210/",
	}
	menu = BuildMenuModel(connectedNoBind)
	assertMenuItem(t, menu, ActionSyncNow, false)
	assertMenuItem(t, menu, ActionOpenWebDevices, true)
	assertMenuItem(t, menu, ActionOpenBindingDir, false)

	// 3. 已连接且多绑定：启用立即同步，多目录以子菜单展开
	connectedMultiBind := connectedNoBind
	connectedMultiBind.Bindings = []BindingStatus{
		{ProjectID: 42, LocalPath: `D:\code\a`, Cursor: 10},
		{ProjectID: 43, LocalPath: `D:\code\b`, Cursor: 20},
	}
	menu = BuildMenuModel(connectedMultiBind)
	assertMenuItem(t, menu, ActionSyncNow, true)
	bindItem, ok := findActionItem(menu.Items, ActionOpenBindingDir)
	if !ok || !bindItem.Enabled || len(bindItem.Children) != 2 {
		t.Fatalf("expected enabled binding submenu with 2 children, got %+v (found=%v)", bindItem, ok)
	}
	for _, child := range bindItem.Children {
		if _, found := menu.FindByID(child.ID); !found {
			t.Fatalf("submenu child ID %d must be discoverable via FindByID", child.ID)
		}
	}

	// 4. 同步进行中：立即同步防重入置灰
	syncing := connectedMultiBind
	syncing.Syncing = true
	assertMenuItem(t, BuildMenuModel(syncing), ActionSyncNow, false)
}

func TestBuildMenuModelTruncatesTooltipToWin32Limit(t *testing.T) {
	snap := Snapshot{
		DeviceName:       strings.Repeat("设备名称很长", 30),
		ConnectionState:  device.StateRetry,
		ConnectionLabel:  "离线 · 重连中",
		ConnectionDetail: strings.Repeat("连接错误明细", 30),
	}
	menu := BuildMenuModel(snap)
	if utf16Len := len(utf16.Encode([]rune(menu.Tooltip))); utf16Len > maxWin32TooltipRunes {
		t.Fatalf("tooltip exceeds Win32 NOTIFYICONDATA UTF-16 limit: %d > %d (%q)", utf16Len, maxWin32TooltipRunes, menu.Tooltip)
	}
}

func assertMenuItem(t *testing.T, model MenuModel, action ActionID, wantEnabled bool) {
	t.Helper()
	item, ok := findActionItem(model.Items, action)
	if !ok {
		t.Fatalf("missing menu item for action %q", action)
	}
	if item.Enabled != wantEnabled {
		t.Fatalf("action %q enabled = %v, want %v (label=%q)", action, item.Enabled, wantEnabled, item.Label)
	}
}

func assertDisabledRuleMenuEntry(t *testing.T, model MenuModel) {
	t.Helper()
	for _, item := range model.Items {
		if strings.Contains(item.Label, "规则文件") {
			if item.Enabled {
				t.Fatalf("unimplemented D2 ruleset entry must be disabled, got %+v", item)
			}
			return
		}
	}
	t.Fatal("expected disabled D2 ruleset entry in menu")
}

func findActionItem(items []MenuItem, action ActionID) (MenuItem, bool) {
	for _, item := range items {
		if item.Action == action && len(item.Children) == 0 {
			return item, true
		}
		if item.Action == action && len(item.Children) > 0 {
			return item, true
		}
		if sub, ok := findActionItem(item.Children, action); ok {
			return sub, true
		}
	}
	return MenuItem{}, false
}
