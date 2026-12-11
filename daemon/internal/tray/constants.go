// Package tray 实现 LabexAgent 桌面端 D5 托盘菜单与本地只读状态 UI。
//
// 唯一职责（constants.go）：集中管理托盘与本地 UI 的可调参数、URL/文案常量与状态映射。
package tray

import "time"

const (
	// DefaultMaxRecentSyncRecords 内存中保留的最近同步观测记录条数上限（非持久事实源）。
	DefaultMaxRecentSyncRecords = 20

	// DefaultHTTPShutdownTimeout 本地只读 UI HTTP 服务的优雅关闭超时。
	DefaultHTTPShutdownTimeout = 3 * time.Second

	// DefaultHTTPReadHeaderTimeout 本地 HTTP 服务器读请求头超时，防止慢连接占用句柄。
	DefaultHTTPReadHeaderTimeout = 5 * time.Second

	// DefaultBootstrapTTL 一次性 bootstrap capability 默认短有效期。
	DefaultBootstrapTTL = 30 * time.Second

	// DefaultUISessionTTL 本机 UI 内存 session 默认有效期。
	DefaultUISessionTTL = 12 * time.Hour

	// MaxUIActionBodyBytes 本机 HTTP POST 动作请求体大小上限。
	//
	// 批次二提到 8 MB：写文件要传内容，覆盖 2 MB 预览上限加 JSON 编码膨胀。
	MaxUIActionBodyBytes = 8 << 20

	// 工作台（批次二）可调参数集中在这里，handler 里不散落魔法数字。
	workspaceTreePageLimit    = 200
	workspacePreviewMaxBytes  = 2 << 20
	workspacePreviewMaxLines  = 2000
	workspaceHardMaxBytes     = 20 << 20
	workspaceBinaryProbeBytes = 8000
	workspaceWriteMaxBytes    = 8 << 20

	// StatsDBFileName 统计库文件名，位于状态目录内（换存储位置后统计从空开始）。
	StatsDBFileName = "stats.db"

	// MaxStatsRows 统计表保留的最大行数；写入后超限即按 started_at 倒序裁剪最旧的行。
	MaxStatsRows = 50000

	// DefaultStatsBusyTimeout 统计库遇到写锁时的等待上限，避免并发读写报 database is locked。
	DefaultStatsBusyTimeout = 5 * time.Second

	// SessionCookieName 本机 UI 会话 cookie 名称（仅作协议常量，只定义一次）。
	SessionCookieName = "labex_ui_session"

	// ReleaseDownloadURL GitHub Releases 只读发布页地址（与 frontend/src/constants/device.js 对齐）。
	ReleaseDownloadURL = "https://github.com/yufeiyang111/LabexCodingAgent/releases"

	// WebDevicesPath Web 端设备管理页相对路径。
	WebDevicesPath = "/devices"

	// TrayWindowClassName Win32 托盘消息窗口类名。
	TrayWindowClassName = "LabexAgentDaemonTrayWindow"

	// maxWin32TooltipRunes Win32 NOTIFYICONDATAW.szTip 最大字符容量（128 uint16 含结尾 NUL）。
	maxWin32TooltipRunes = 127

	// trayCommandIDBase Win32 弹出菜单命令 ID 起始值，与内部自定义消息保持隔离。
	trayCommandIDBase = 1001
)

// workspaceIgnoredDirs 是文件树默认不显示的目录名（设计 §5.1）。
//
// 只定义一次：handler 与测试都读它，避免散落成多份字面量。
var workspaceIgnoredDirs = map[string]struct{}{
	"node_modules": {},
	".git":         {},
	"target":       {},
	"dist":         {},
	"build":        {},
	".venv":        {},
	"__pycache__":  {},
	".idea":        {},
	".vscode":      {},
}

// 连接状态补充枚举（与 device.State* 共同覆盖全部运行态）。
const (
	ConnectionStateUnpaired   = "unpaired"
	ConnectionStateConnecting = "connecting"
	ConnectionStateError      = "error"
	// ConnectionStateUnknown 表示「暂时无法确认」。
	// 典型场景：service 刚启动还没成功读过凭据库，或读凭据库暂时失败
	// 且此前从未读到过。它不等于未配对，不能据此提示用户重新配对。
	ConnectionStateUnknown = "unknown"
)

// ConnectionLabel 映射权威设备/连接状态到与 Web 端对齐的中文语义文案。
func ConnectionLabel(state string) string {
	switch state {
	case ConnectionStateUnpaired:
		return "未配对"
	case ConnectionStateUnknown:
		return "状态未知"
	case ConnectionStateError:
		return "凭据库不可用"
	case ConnectionStateConnecting:
		return "连接中"
	case "connected":
		return "在线 · 已连接"
	case "pending":
		return "待确认"
	case "retry":
		return "离线 · 重连中"
	case "revoked":
		return "已吊销"
	case "protocol":
		return "协议不兼容"
	default:
		return "未知状态"
	}
}
