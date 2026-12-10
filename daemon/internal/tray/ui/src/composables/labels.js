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
