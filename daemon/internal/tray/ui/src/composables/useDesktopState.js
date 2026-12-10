// 状态投影与受控动作。
//
// 状态刷新带序号，慢返回的旧响应不覆盖较新响应——这是原 app.js 的契约，
// 迁移后保持不变。动作按钮的禁用原因由 syncDisableReason / shutdownDisableReason
// 给出，判定顺序同样是契约。

import { reactive, readonly } from 'vue'
import { getActiveSyncs, isSyncActive, recentKey, SESSION_REASONS } from './labels.js'
import {
  hasCap,
  readJSONResponse,
  sessionUnavailableReason,
  setSessionState,
  startJSONPost,
} from './useSession.js'

export const POLL_INTERVAL_MS = 2000
export const THEME_KEY = 'labex-tray-ui-theme'

const state = reactive({
  snapshot: null,
  statusUnreachable: false,
  unreachableMessage: '',
  statusSeq: 0,
  latestAppliedSeq: 0,
  statusInFlight: 0,
  manualRefreshPending: false,
  pollTimer: null,
  syncSubmitting: false,
  syncFeedback: null,
  acceptedBaselineKey: '',
  sawActiveSinceAccepted: false,
  shutdownConfirmOpen: false,
  shutdownSubmitting: false,
  shuttingDown: false,
  shutdownFeedback: null,
  stats: null,
  statsError: '',
})

export const syncDisableReason = (snap) => {
  if (state.shuttingDown) return '后台服务正在退出…'
  if (state.syncSubmitting) return '正在发送同步请求…'
  if (state.statusUnreachable || !snap) return '本地状态服务不可达，暂无法同步'
  const sReason = sessionUnavailableReason('sync')
  if (sReason) return sReason
  if (snap.pairedKnown === false) return '凭据状态未知，暂无法同步'
  if (!snap.paired) return '本机尚未配对，请先运行 labex-daemon pair'
  if (!Array.isArray(snap.bindings) || snap.bindings.length === 0) {
    return '尚未绑定本地目录，请先配置 --bind 或 config.json'
  }
  if (snap.capabilities && snap.capabilities.sync === false) {
    return '当前设备未启用文件同步能力'
  }
  if (snap.connectionState !== 'connected') {
    return `设备尚未在线（当前：${snap.connectionLabel || snap.connectionState}）`
  }
  if (isSyncActive(snap)) return '已有同步活动正在进行，请等待当前任务完成'
  return ''
}

export const shutdownDisableReason = () => {
  if (state.shuttingDown) return '正在退出后台服务…'
  if (state.shutdownSubmitting) return '正在请求停止后台服务…'
  return sessionUnavailableReason('shutdown')
}

// showsShutdownSection 报告是否展示「退出后台」区块。
//
// Windows 由系统托盘负责退出，页面不提供入口；只有 Linux 桌面会话才显示。
export const showsShutdownSection = (snap) => Boolean(snap && snap.os === 'linux')

// isConfirmedUnpaired 只在「确认无凭据」时为 true。
//
// 凭据状态未知（pairedKnown=false）时不得误显示未配对引导：空 deviceId 不等于未配对。
export const isConfirmedUnpaired = (snap) =>
  Boolean(snap && snap.pairedKnown && !snap.paired && snap.connectionState === 'unpaired')

function enterShuttingDownState() {
  state.shuttingDown = true
  state.shutdownSubmitting = false
  state.shutdownConfirmOpen = false
  if (state.pollTimer !== null) {
    clearInterval(state.pollTimer)
    state.pollTimer = null
  }
  state.shutdownFeedback = {
    kind: 'info',
    message: '正在退出：后台服务正在清理并停止运行，本窗口可关闭。',
  }
}

export const enterShuttingDown = enterShuttingDownState

function applyStatus(data) {
  state.snapshot = data
  state.statusUnreachable = false
  state.unreachableMessage = ''
  if (state.syncFeedback && state.syncFeedback.kind === 'accepted') {
    if (isSyncActive(data)) {
      state.sawActiveSinceAccepted = true
    } else if (
      state.sawActiveSinceAccepted ||
      recentKey(data.recentSyncs) !== state.acceptedBaselineKey
    ) {
      state.syncFeedback = null
    }
  }
}

export async function refreshStatus({ manual = false } = {}) {
  if (state.shuttingDown) return
  if (!manual && state.statusInFlight > 0) return
  if (manual && state.manualRefreshPending) return

  const seq = ++state.statusSeq
  state.statusInFlight += 1
  if (manual) state.manualRefreshPending = true

  try {
    const resp = await fetch('/api/status', { cache: 'no-store' })
    const data = await resp.json().catch(() => null)
    if (!resp.ok) {
      if (resp.status === 503 && data && data.code === 'service_stopping') {
        enterShuttingDownState()
        return
      }
      throw new Error((data && data.message) || `HTTP ${resp.status}`)
    }
    if (!data) throw new Error('无效状态响应')
    if (state.shuttingDown || seq < state.latestAppliedSeq) return
    state.latestAppliedSeq = seq
    applyStatus(data)
  } catch (err) {
    if (state.shuttingDown || seq < state.latestAppliedSeq) return
    state.latestAppliedSeq = seq
    state.statusUnreachable = true
    state.unreachableMessage = `无法读取本地状态接口（daemon 可能已停止）：${err.message}`
  } finally {
    state.statusInFlight = Math.max(0, state.statusInFlight - 1)
    if (manual) state.manualRefreshPending = false
  }
}

export async function refreshStats() {
  try {
    const resp = await fetch('/api/stats', { cache: 'no-store' })
    const data = await resp.json().catch(() => null)
    if (!resp.ok || !data) {
      state.statsError = (data && data.message) || `HTTP ${resp.status}`
      return
    }
    state.stats = data
    state.statsError = ''
  } catch (err) {
    state.statsError = err.message
  }
}

async function runProtectedAction(path, { flagKey, feedbackKey, pendingMsg, prefix, onSuccess }) {
  state[flagKey] = true
  state[feedbackKey] = { kind: 'info', message: pendingMsg }
  try {
    const { resp, code, message } = await readJSONResponse(startJSONPost(path, {}))
    if (
      resp.status === 202 ||
      (path === '/api/shutdown' && resp.status === 503 && code === 'service_stopping')
    ) {
      onSuccess()
    } else {
      const unauth =
        resp.status === 401 ||
        code === 'session_expired' ||
        code === 'session_revoked' ||
        code === 'unauthorized'
      if (unauth) {
        setSessionState('revoked', [], SESSION_REASONS.revoked)
        state.shutdownConfirmOpen = false
      }
      state[feedbackKey] = {
        kind: 'danger',
        message: unauth
          ? SESSION_REASONS.revoked
          : message || `${prefix}（HTTP ${resp.status}）`,
      }
      if (path === '/api/sync' && (resp.status === 409 || resp.status === 503)) {
        refreshStatus({ manual: false })
      }
    }
  } catch (err) {
    state[feedbackKey] = { kind: 'danger', message: `${prefix}：${err.message}` }
  } finally {
    state[flagKey] = false
  }
}

export const triggerSync = () => {
  if (syncDisableReason(state.snapshot)) return
  return runProtectedAction('/api/sync', {
    flagKey: 'syncSubmitting',
    feedbackKey: 'syncFeedback',
    pendingMsg: '正在向后台发送同步请求…',
    prefix: '发送同步请求失败',
    onSuccess: () => {
      state.acceptedBaselineKey = recentKey(state.snapshot && state.snapshot.recentSyncs)
      state.sawActiveSinceAccepted = false
      state.syncFeedback = {
        kind: 'accepted',
        message:
          '同步请求已接受，正在等待同步状态更新（结果以下方同步活动与最近记录为准）。',
      }
      refreshStatus({ manual: false })
    },
  })
}

export const openShutdownConfirm = () => {
  if (!hasCap('shutdown') || state.shuttingDown) return
  state.shutdownConfirmOpen = true
  state.shutdownFeedback = null
}

export const cancelShutdownConfirm = () => {
  state.shutdownConfirmOpen = false
}

export const confirmShutdown = () => {
  if (state.shuttingDown || state.shutdownSubmitting || !hasCap('shutdown')) return
  return runProtectedAction('/api/shutdown', {
    flagKey: 'shutdownSubmitting',
    feedbackKey: 'shutdownFeedback',
    pendingMsg: '正在请求停止后台服务…',
    prefix: '发送退出请求失败',
    onSuccess: enterShuttingDownState,
  })
}

export const startPolling = () => {
  if (state.pollTimer !== null) return
  refreshStatus({ manual: false })
  state.pollTimer = setInterval(() => refreshStatus({ manual: false }), POLL_INTERVAL_MS)
}

export const stopPolling = () => {
  if (state.pollTimer !== null) {
    clearInterval(state.pollTimer)
    state.pollTimer = null
  }
}

export function applyTheme(mode) {
  if (mode === 'dark' || mode === 'light') {
    document.documentElement.setAttribute('data-theme', mode)
  } else {
    document.documentElement.removeAttribute('data-theme')
  }
}

export function initTheme() {
  const saved = localStorage.getItem(THEME_KEY)
  if (saved) applyTheme(saved)
}

export function toggleTheme() {
  const cur = document.documentElement.getAttribute('data-theme')
  const prefersDark = Boolean(
    window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches,
  )
  const next = (cur ? cur === 'dark' : prefersDark) ? 'light' : 'dark'
  applyTheme(next)
  localStorage.setItem(THEME_KEY, next)
}

export const uiState = readonly(state)
export { getActiveSyncs, isSyncActive }
