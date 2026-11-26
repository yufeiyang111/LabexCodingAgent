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

/** daemon 注册与运行两步命令模板。 */
export const DAEMON_RUN_COMMAND = 'labex-daemon run'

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
