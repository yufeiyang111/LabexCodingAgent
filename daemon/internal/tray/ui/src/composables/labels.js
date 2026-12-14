// 展示层常量与纯格式化函数。
//
// 从状态层拆出来：这些是不依赖任何运行时状态的纯数据与纯函数，
// 视图和状态层都用得到，放一起会让状态层超出行数上限。

export const SYNC_STATE_LABELS = {
  notify_received: '收到云端通知',
  notify_deferred: '排队等待补充对账',
  pull_sent: '等待云端响应',
  batch_started: '开始接收同步批次',
  chunk_received: '接收分片中',
  batch_complete: '分片收齐待校验',
  applying: '正在写盘应用',
  page_applied: '本页已写盘（等待确认）',
  journal_committed: '已提交同步日志',
  completed: '完成',
  failed: '失败',
  timed_out: '响应超时',
  detached: '连接已断开',
}

export const SOURCE_LABELS = {
  manual: '手动触发',
  notify: '云端通知',
  pull_all: '全量拉取',
}

export const SESSION_REASONS = {
  exchanging: '正在验证桌面窗口会话…',
  readonly: '当前通过浏览器只读打开；如需执行操作请从桌面窗口打开',
  rejected: '窗口来源验证未通过，当前只读',
  failed: '一次性凭证已使用或过期，请重新从桌面窗口打开',
  revoked: '当前窗口会话已过期或被撤销，请重新打开桌面窗口获取新会话',
}

export const labelOf = (table, key, fallback) =>
  Object.prototype.hasOwnProperty.call(table, key) ? table[key] : fallback

export const getActiveSyncs = (snap) =>
  snap && Array.isArray(snap.activeSyncs) ? snap.activeSyncs : []

export const isSyncActive = (snap) =>
  Boolean(snap && (snap.syncing || getActiveSyncs(snap).length > 0))

export const formatErr = (x) =>
  x && x.error ? (x.errorKind ? `[${x.errorKind}] ${x.error}` : x.error) : ''

export const formatSyncMetrics = (rec) =>
  [
    `写盘 ${rec.appliedFiles ?? rec.files ?? 0} / 包内 ${rec.files ?? 0} 文件`,
    rec.cursor ? `cursor ${rec.cursor}` : '',
    rec.totalMs > 0 ? `total ${rec.totalMs}ms` : '',
  ]
    .filter(Boolean)
    .join(' · ')

export const formatTime = (iso) => {
  if (!iso) return '-'
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? '-' : d.toLocaleTimeString()
}

// formatClock 把 ISO 时间戳显示成「时:分」：看板上的「上次同步」不需要秒。
export const formatClock = (iso) => {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return ''
  const pad = (n) => String(n).padStart(2, '0')
  return `${pad(d.getHours())}:${pad(d.getMinutes())}`
}

// relativeFromISO 把 ISO 时间戳转成相对时间；空值或非法值返回空串。
//
// formatRelativeTime 吃的是 Unix 秒，而 /api/status 的 recordedAt 是 ISO 串，
// 转换只在这里做一次，视图层不用各自 new Date()。
export const relativeFromISO = (iso) => {
  if (!iso) return ''
  const ms = new Date(iso).getTime()
  if (!Number.isFinite(ms)) return ''
  return formatRelativeTime(Math.floor(ms / 1000))
}

// formatDuration 把毫秒显示成便于扫读的时长：不足 1 秒显示毫秒，超过 1 分钟显示分秒。
export const formatDuration = (ms) => {
  const value = Number(ms)
  if (!Number.isFinite(value) || value <= 0) return '—'
  if (value < 1000) return `${Math.round(value)} ms`
  const seconds = value / 1000
  if (seconds < 60) return `${seconds.toFixed(1)} 秒`
  const minutes = Math.floor(seconds / 60)
  return `${minutes} 分 ${Math.round(seconds % 60)} 秒`
}

// formatBytes 把字节数显示成便于阅读的大小；非法或非正数一律显示 0 B。
export const formatBytes = (bytes) => {
  const value = Number(bytes)
  if (!Number.isFinite(value) || value <= 0) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let size = value
  let index = 0
  while (size >= 1024 && index < units.length - 1) {
    size /= 1024
    index += 1
  }
  return `${index === 0 ? size : size.toFixed(1)} ${units[index]}`
}

// recentKey 用来判断「最近同步记录是否换了一批」，供 accepted 态的反馈清理。
export const recentKey = (recs) =>
  !Array.isArray(recs) || recs.length === 0
    ? ''
    : [
        recs[0].workspaceId || '',
        recs[0].operationId || '',
        recs[0].state || '',
        recs[0].recordedAt || '',
      ].join(':')

const basenameOf = (fullPath) => {
  const trimmed = String(fullPath || '').replace(/[\\/]+$/, '')
  if (!trimmed) return String(fullPath || '')
  const parts = trimmed.split(/[\\/]/).filter(Boolean)
  return parts.length > 0 ? parts[parts.length - 1] : trimmed
}

// workspaceLabel 生成工作区展示名：云端取 name 或「项目 <id>」，本地取 name 或末段目录名。
export const workspaceLabel = (entry) => {
  if (!entry) return '工作台'
  const name = String(entry.name || '').trim()
  if (entry.kind === 'cloud' || entry.projectId !== undefined || (typeof entry.id === 'number' && entry.id > 0)) {
    const id = entry.projectId !== undefined ? entry.projectId : entry.id
    return name || `项目 ${id}`
  }
  return name || basenameOf(entry.path) || '工作台'
}

// pathTail 保留路径最后两段并用 … 省略前缀；不超过两段时原样返回。
export const pathTail = (fullPath) => {
  const raw = String(fullPath || '')
  if (!raw) return ''
  const sep = raw.includes('\\') ? '\\' : '/'
  const cleaned = raw.replace(/[\\/]+$/, '')
  const parts = cleaned.split(/[\\/]/).filter(Boolean)
  if (parts.length <= 2) return raw
  return `…${sep}${parts.slice(-2).join(sep)}`
}

// formatRelativeTime 把 Unix 秒时间戳格式化为紧凑的相对时间。
export const formatRelativeTime = (unixSec, nowSec = Math.floor(Date.now() / 1000)) => {
  const ts = Number(unixSec)
  if (!Number.isFinite(ts) || ts <= 0) return ''
  const diff = Math.max(0, Math.floor(nowSec - ts))
  if (diff < 60) return '刚刚'
  if (diff < 3600) return `${Math.floor(diff / 60)} 分钟前`
  if (diff < 86400) return `${Math.floor(diff / 3600)} 小时前`
  if (diff < 2 * 86400) return '昨天'
  if (diff < 7 * 86400) return `${Math.floor(diff / 86400)} 天前`
  const d = new Date(ts * 1000)
  const now = new Date(nowSec * 1000)
  if (d.getFullYear() === now.getFullYear()) {
    return `${d.getMonth() + 1}月${d.getDate()}日`
  }
  const pad = (n) => String(n).padStart(2, '0')
  return `${d.getFullYear()}/${pad(d.getMonth() + 1)}/${pad(d.getDate())}`
}
