// 唯一职责：daemon 模式下的一次同步——POST 触发 → 轮询 status → 投影成进度视图。
// 边界：不写文件（daemon 写）、不判定冲突（daemon 判定）、不决定执行主体（S7 的 executor 路由）。
// 设计模式：依赖注入（api / 定时器 / 时钟可替换）+ Observer（状态用 ref 暴露）。

import { computed, ref } from 'vue'

// 相对路径而不是 '@/'：composable 要能被 node --test 直接加载，Node 不认 Vite 别名。
import { DAEMON_SYNC_POLL_INTERVAL_MS } from '../../constants/sync.js'
import { buildDaemonProgressView, isDaemonActivePhase } from './daemonSyncView.js'

function errorMessage(error) {
  return error instanceof Error ? error.message : String(error)
}

/**
 * @param {object} options
 * @param {object} options.api          需提供 trigger(projectId) 与 status(projectId)
 * @param {() => number} [options.now]  时钟，缺省 Date.now
 * @param {Function} [options.setTimer] 缺省 setTimeout
 * @param {Function} [options.clearTimer] 缺省 clearTimeout
 * @param {number} [options.pollIntervalMs] 缺省 DAEMON_SYNC_POLL_INTERVAL_MS
 */
export function useDaemonSync(options = {}) {
  const api = options.api ?? {}
  const now = typeof options.now === 'function' ? options.now : () => Date.now()
  const setTimer = options.setTimer ?? ((fn, ms) => setTimeout(fn, ms))
  const clearTimer = options.clearTimer ?? ((handle) => clearTimeout(handle))
  const pollIntervalMs = Number(options.pollIntervalMs) > 0 ? Number(options.pollIntervalMs) : DAEMON_SYNC_POLL_INTERVAL_MS

  const status = ref(null)
  const queued = ref(false)
  const busy = ref(false)
  const startedAt = ref(0)
  const clock = ref(now())
  const failure = ref(null)
  let pollTimer = null

  const progressView = computed(() => buildDaemonProgressView(
    failure.value ? { ...status.value, phase: 'failed', error: failure.value } : status.value,
    { startedAt: startedAt.value, now: clock.value, queued: queued.value }
  ))

  function stopPolling() {
    if (pollTimer != null) {
      clearTimer(pollTimer)
      pollTimer = null
    }
  }

  function tick() {
    clock.value = now()
  }

  async function pollOnce(projectId) {
    let body
    try {
      body = await api.status(projectId)
    } catch (error) {
      // 接口失败 → 显式失败并停止，不得假装成功（FR-T-01 Err）。
      stopPolling()
      busy.value = false
      failure.value = errorMessage(error)
      return
    }
    const data = body?.data ?? body
    status.value = data
    tick()
    const phase = data?.phase ?? 'idle'
    if (isDaemonActivePhase(phase)) {
      pollTimer = setTimer(() => { pollTimer = null; void pollOnce(projectId) }, pollIntervalMs)
      return
    }
    stopPolling()
    busy.value = false
  }

  /** 单次探查状态：挂载、切项目或 Agent 完成后同步最新的 L2 自动同步进度与降级原因。 */
  async function refreshStatus(projectId) {
    if (!projectId || typeof api.status !== 'function' || busy.value) {
      return null
    }
    try {
      const body = await api.status(projectId)
      const data = body?.data ?? body
      failure.value = null
      status.value = data
      tick()
      if (isDaemonActivePhase(data?.phase ?? 'idle')) {
        busy.value = true
        stopPolling()
        pollTimer = setTimer(() => { pollTimer = null; void pollOnce(projectId) }, pollIntervalMs)
      }
      return data
    } catch {
      return null
    }
  }

  /**
   * 触发一次同步并开始轮询。
   *
   * @returns {Promise<{queued: boolean, inProgress: boolean}>} 云端对触发的判定
   */
  async function trigger(projectId) {
    stopPolling()
    failure.value = null
    status.value = null
    queued.value = false
    startedAt.value = now()
    clock.value = startedAt.value
    busy.value = true
    try {
      const body = await api.trigger(projectId)
      const data = body?.data ?? body
      queued.value = Boolean(data?.queued)
      if (queued.value) {
        // 设备离线：没有东西可轮询。上线后由 daemon 自动同步，面板显示「已排队」。
        busy.value = false
        return { queued: true, inProgress: Boolean(data?.inProgress) }
      }
      void pollOnce(projectId)
      return { queued: false, inProgress: Boolean(data?.inProgress) }
    } catch (error) {
      busy.value = false
      failure.value = errorMessage(error)
      return { queued: false, inProgress: false, error: failure.value }
    }
  }

  /** 用户离开页面或切换项目时调用：停止轮询，不改变已有状态。 */
  function stop() {
    stopPolling()
    busy.value = false
  }

  return {
    status,
    queued,
    busy,
    progressView,
    trigger,
    refreshStatus,
    stop
  }
}
