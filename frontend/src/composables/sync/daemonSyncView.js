// 唯一职责：把云端 status 响应投影成与浏览器版同形状的进度视图（daemon 模式）。
// 边界：纯函数；数字全部来自 daemon 的 sync.progress（经 status 透传），这里不估算进度（FR-P-03）。
// 与 syncProgressView.buildSyncProgressView 的输出字段一致，让 SyncProgressBar 不必区分两种执行主体。

import { SYNC_STATES } from './syncSessionState.js'

/** 云端 SyncSessionRegistry.Phase → 浏览器版状态名。 */
const PHASE_TO_STATE = Object.freeze({
  idle: SYNC_STATES.IDLE,
  notified: SYNC_STATES.SCANNING,
  pulling: SYNC_STATES.SCANNING,
  delivering: SYNC_STATES.PLANNING,
  batch_complete: SYNC_STATES.APPLYING,
  applied: SYNC_STATES.DONE,
  failed: SYNC_STATES.FAILED
})

/** daemon 上报的细粒度阶段 → 浏览器版状态名。比会话相位更具体时优先。 */
const PROGRESS_PHASE_TO_STATE = Object.freeze({
  pulling: SYNC_STATES.SCANNING,
  verifying: SYNC_STATES.PLANNING,
  applying: SYNC_STATES.APPLYING
})

const ACTIVE_PHASES = new Set(['notified', 'pulling', 'delivering', 'batch_complete'])
export const DAEMON_TERMINAL_PHASES = Object.freeze(['applied', 'failed'])

/** 会话是否已到终态（不再需要轮询）。 */
export function isDaemonTerminalPhase(phase) {
  return DAEMON_TERMINAL_PHASES.includes(phase)
}

/** 会话是否仍在进行（需要继续轮询）。 */
export function isDaemonActivePhase(phase) {
  return ACTIVE_PHASES.has(phase)
}

/**
 * @param {object} status GET /sync/{ws}/status 的 data
 * @param {object} options
 * @param {number} [options.startedAt] 本次同步开始时间戳（ms）
 * @param {number} [options.now]       当前时间戳（ms）
 * @param {boolean} [options.queued]   触发时云端报告已排队（设备离线）
 */
export function buildDaemonProgressView(status, options = {}) {
  const phase = status?.phase ?? 'idle'
  const progressPhase = status?.progressPhase ?? null
  const queued = Boolean(options.queued)
  const error = status?.error ?? null

  let state
  if (queued && !isDaemonTerminalPhase(phase)) {
    // 排队不是任何一个"进行中"状态：面板要据此显示「设备离线，已排队」（FR-D-03）。
    state = SYNC_STATES.IDLE
  } else if (phase === 'applied') {
    state = SYNC_STATES.DONE
  } else if (phase === 'failed') {
    state = SYNC_STATES.FAILED
  } else if (progressPhase && PROGRESS_PHASE_TO_STATE[progressPhase] && isDaemonActivePhase(phase)) {
    state = PROGRESS_PHASE_TO_STATE[progressPhase]
  } else {
    state = PHASE_TO_STATE[phase] ?? SYNC_STATES.IDLE
  }

  // 分母为 0 表示还没拿到包（pulling 阶段）：用不确定态而不是假的 0%。
  const total = Math.max(Number(status?.total ?? 0) || 0, 0)
  const done = Math.min(Math.max(Number(status?.applied ?? 0) || 0, 0), total)
  const indeterminate = total === 0 && isDaemonActivePhase(phase) && !queued
  const percent = total === 0
    ? (state === SYNC_STATES.DONE || state === SYNC_STATES.FAILED ? 100 : 0)
    : Math.round((done / total) * 100)

  const startedAt = Number(options.startedAt ?? 0) || 0
  const now = Number(options.now ?? 0) || 0
  const elapsedMs = startedAt > 0 && now > startedAt ? now - startedAt : 0
  const remainingMs = done > 0 && total > done && elapsedMs > 0
    ? Math.round((elapsedMs / done) * (total - done))
    : null

  return {
    state,
    phase,
    queued,
    total,
    done,
    percent,
    indeterminate,
    currentPath: state === SYNC_STATES.APPLYING && done < total ? (status?.currentPath ?? null) : null,
    conflicts: Number(status?.conflicts ?? 0) || 0,
    skipped: Number(status?.skipped ?? 0) || 0,
    elapsedMs,
    remainingMs,
    error,
    complete: Boolean(status?.complete) || state === SYNC_STATES.DONE
  }
}
