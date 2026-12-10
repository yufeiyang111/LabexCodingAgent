// 同步记录的纯派生：活跃同步行与最近结果行。
//
// 「未知 state 绝不误报完成」是契约：只有 completed / failed / timed_out 三个已知终态
// 才给结论，其余一律显示「状态未知」/「状态未标注」。判定放在这里而不是组件里，
// 组件只渲染，测试直接钉住这条契约。

import {
  formatErr,
  formatSyncMetrics,
  formatTime,
  labelOf,
  SOURCE_LABELS,
  SYNC_STATE_LABELS,
} from './labels.js'

const KNOWN_TERMINAL_STATES = new Set(['completed', 'failed', 'timed_out'])

const asArray = (value) => (Array.isArray(value) ? value : [])

export const activeSyncRows = (activeSyncs) =>
  asArray(activeSyncs).map((act) => {
    const phase = labelOf(SYNC_STATE_LABELS, act.phase, act.phase || '进行中')
    const src = labelOf(SOURCE_LABELS, act.source, act.source || '')
    const detail =
      formatErr(act) ||
      [
        act.page ? `第 ${act.page} 页${act.hasMore ? '（仍有续页）' : ''}` : '',
        `包内 ${act.files ?? 0} / 写盘 ${act.appliedFiles ?? 0} 文件`,
        act.cursor ? `cursor ${act.cursor}` : '',
      ]
        .filter(Boolean)
        .join(' · ')
    return {
      title: `project ${act.workspaceId} · ${phase}${src ? `（${src}）` : ''}`,
      detail,
      tag: act.phase || '-',
    }
  })

export const recentSyncRows = (recentSyncs) =>
  asArray(recentSyncs).map((rec) => {
    const outcome = KNOWN_TERMINAL_STATES.has(rec.state)
      ? SYNC_STATE_LABELS[rec.state]
      : rec.state
        ? '状态未知'
        : '状态未标注'
    const errText = formatErr(rec)
    let detail
    if (errText) {
      detail = `${outcome}: ${errText}`
    } else if (rec.state === 'failed' || rec.state === 'timed_out') {
      detail = `${outcome}: 同步未正常结束`
    } else {
      detail = formatSyncMetrics(rec)
    }
    return {
      title: `${rec.workspaceId ? `project ${rec.workspaceId}` : '同步事件'} · ${outcome}`,
      detail,
      tag: formatTime(rec.recordedAt),
    }
  })
