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

	// 工作台（批次二）可调参数集中在这里，handler 里不散落魔法数字。
	//
	// 工作台不截断文件：打开一个文件就要看到它的全部内容。部分预览会给用户一个
	// 会丢数据的编辑界面——保存会把预览到的那部分写回磁盘，尾部直接消失。
	// 因此这里没有「预览上限」，只有一条单文件上限：读和写共用同一个数，
	// 保证「能打开的文件一定能原样保存回去」。
	workspaceTreePageLimit    = 200
	workspaceBinaryProbeBytes = 8000

	// 工作区搜索（第 8 轮批次 A）集中可调参数与硬上限。
	workspaceFindDefaultLimit    = 200
	workspaceFindMaxLimit        = 500
	workspaceFindMaxScannedFiles = 10000
	workspaceFindMaxDuration     = 3 * time.Second
	workspaceFindLineMaxRunes    = 200

	// workspaceMaxFileBytes 单文件上限，读写共用。
	//
	// 对齐 Monaco 的分层行为（textModel.js: LARGE_FILE_SIZE_THRESHOLD = 20 MB、
	// LARGE_FILE_LINE_COUNT_THRESHOLD = 300K 行）：超过这两个阈值的文件 Monaco
	// 会关掉语法着色与折叠，但仍能打开、编辑、保存。上限本身放在 256 MB——
	// 比 Monaco 的降级阈值宽得多，留出「能打开但不着色」这一档。
	//
	// 不设无上限：这条链路上同一份内容会同时在内存里存在五份
	// （os.ReadFile 的字节 + json.Marshal 的 buffer + 网络 + resp.json 的字符串 +
	// Monaco 的 pieceTree），峰值约是文件大小的 5~6 倍，且 json.Marshal 期间
	// 服务端同步阻塞，/api/status 也无法响应。
	workspaceMaxFileBytes = 256 << 20

	// MaxUIActionBodyBytes 本机 HTTP POST 动作请求体大小上限。
	//
	// 写文件接口要传整份内容，JSON 编码还会让引号、换行、非 ASCII 字符膨胀，
	// 所以上限必须高于 workspaceMaxFileBytes，否则「能打开但存不回去」。
	// 其余动作（配对、设置、同步）的请求体都远小于此，多出来的空间用不上也无害。
	MaxUIActionBodyBytes = workspaceMaxFileBytes + (64 << 20)

	// StatsDBFileName 统计库文件名，位于状态目录内（换存储位置后统计从空开始）。
	StatsDBFileName = "stats.db"

	// MaxStatsRows 统计表保留的最大行数；写入后超限即按 started_at 倒序裁剪最旧的行。
	MaxStatsRows = 50000

	// DefaultStatsBusyTimeout 统计库遇到写锁时的等待上限，避免并发读写报 database is locked。
	DefaultStatsBusyTimeout = 5 * time.Second

	// 账号代理（批次二）可调参数。
	DefaultAccountActionTimeout = 20 * time.Second
	accountCaptchaCacheLimit    = 16
	accountCaptchaMaxAge        = 3 * time.Minute
	accountCaptchaMaxImageBytes = 256 << 10
	accountAvatarFileName       = "account-avatar.bin"
	accountAvatarMaxBytes       = 2 << 20
	accountOAuthAttemptMaxAge   = 5 * time.Minute
	accountOAuthMaxPending      = 16

	// 云端项目列表与首次下载解压（批次三）集中可调参数与上限。
	cloudProjectTempZipPrefix     = ".download-"
	cloudProjectTempZipSuffix     = ".zip.tmp"
	cloudProjectTempExtractPrefix = ".extract-"
	DefaultCloudProjectTimeout    = 3 * time.Minute
	cloudProjectMaxArchiveBytes   = 500 << 20
	cloudProjectMaxExtractedBytes = 2 << 30
	cloudProjectMaxEntryBytes     = 256 << 20
	cloudProjectMaxExtractedFiles = 50000
	cloudProjectSlugMaxRunes      = 64
	cloudProjectMaxMetaBytes      = 4 << 20
	// cloudProjectRenameAttempts / cloudProjectRenameBackoff 控制解压目录挪位的重试次数与退避基数。
	// Windows 上目标名被安全软件瞬时占用时改名会返回 ACCESS_DENIED，退避后重试即可成功。
	cloudProjectRenameAttempts = 6
	cloudProjectRenameBackoff  = 40 * time.Millisecond

	// DefaultUIPort 是本机 UI 服务优先监听的固定端口。
	//
	// 页面 Origin 决定 localStorage 的隔离域：端口每次随机，主题、侧栏宽度、
	// 上次打开的工作区与标签状态下次就一个都读不到。固定端口让这些本机偏好
	// 能跨重启保留。认证边界不在这里——会话 cookie（HttpOnly + SameSite=Strict）、
	// 一次性 bootstrap、精确 Host/Origin 校验都照旧。
	DefaultUIPort = 43210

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
