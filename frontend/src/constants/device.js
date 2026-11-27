// 唯一职责：设备管理的可调参数、状态/平台文案与公共错误判据。
// 边界：只放常量与纯展示/判别辅助，不放请求、轮询与界面状态。

/** 设备列表与配对码倒计时共用的单一轮询间隔（ms，3-5 秒范围内）。 */
export const DEVICE_POLL_INTERVAL_MS = 4000

/** 有活跃配对码时用于刷新剩余有效期的节拍步长（ms），由同一轮询定时器驱动。 */
export const DEVICE_COUNTDOWN_TICK_MS = 1000

/** 后端未返回有效过期时间时的兜底有效期（秒，与后端默认 5 分钟对齐）。 */
export const PAIR_CODE_FALLBACK_TTL_SECONDS = 300

/** 设备状态枚举（与后端 AgentDeviceService 一致）。 */
export const DEVICE_STATUS = Object.freeze({
  PENDING: 'pending',
  ACTIVE: 'active',
  REVOKED: 'revoked'
})

export const DEVICE_STATUS_LABELS = Object.freeze({
  pending: '待确认',
  active: '已激活',
  revoked: '已吊销'
})

export const DEVICE_OS_LABELS = Object.freeze({
  windows: 'Windows',
  linux: 'Linux',
  darwin: 'macOS',
  macos: 'macOS',
  unknown: '未知系统'
})

/** 吊销未填写自定义原因时的默认审计说明。 */
export const DEVICE_DEFAULT_REVOKE_REASON = '用户在设备管理页吊销'

/** 同步因缺少已确认设备失败时的错误文本特征（后端 SyncWorkspaceService.resolveTargetDevice）。 */
export const NO_CONFIRMED_DEVICE_ERROR_RE = /没有已确认的?设备/

/** 桌面端 daemon GitHub Releases 下载页地址。 */
export const DAEMON_RELEASE_URL = 'https://github.com/yufeiyang111/LabexCodingAgent/releases'

/** daemon 注册与运行命令模板。 */
export const DAEMON_RUN_COMMAND = 'labex-daemon run'

/** 设备管理页空状态引导文案（集中在此管理，不在组件模板内联）。 */
export const DAEMON_GUIDE_HEADER = Object.freeze({
  title: '尚未配对任何桌面端设备',
  subtitle: '按下面三步完成安装并启动 labex-daemon，即可将云端变更高速同步到本地目录：'
})

export const DAEMON_GUIDE_DOWNLOAD = Object.freeze({
  title: '第一步：下载桌面端程序',
  description: '前往 GitHub Releases 下载对应系统二进制（Windows 选 labex-daemon-windows-amd64.exe，Linux 选 linux-amd64 或 linux-arm64；暂不支持 macOS），放入可执行目录并加入 PATH：',
  linkLabel: '前往 GitHub Releases 下载',
  url: DAEMON_RELEASE_URL
})

export const DAEMON_GUIDE_PAIR = Object.freeze({
  title: '第二步：生成配对码并注册本机',
  description: '点击上方「添加设备」获取一次性配对码，并在本机终端运行：'
})

export const DAEMON_GUIDE_RUN = Object.freeze({
  title: '第三步：在网页确认并启动常驻运行',
  description: '注册后设备会以「待确认」出现在这里，点击「确认添加」，然后在本机运行下面命令（保持终端窗口开着，或按 README「桌面端 daemon」一节配置开机自启）：'
})

export function deviceStatusLabel(status) {
  return DEVICE_STATUS_LABELS[status] ?? status ?? '未知状态'
}

export function deviceOsLabel(os) {
  const key = String(os || '').trim().toLowerCase()
  return DEVICE_OS_LABELS[key] ?? (os || '未知系统')
}

export function isNoConfirmedDeviceError(message) {
  return typeof message === 'string' && NO_CONFIRMED_DEVICE_ERROR_RE.test(message)
}

export function buildDaemonPairCommand(serverUrl, code) {
  const origin = String(serverUrl || '').trim() || 'http://127.0.0.1:8080'
  const pairCode = String(code || '').trim() || '<配对码>'
  return `labex-daemon pair --server ${origin} --code ${pairCode}`
}
