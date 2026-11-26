// 唯一职责：把"这次同步由谁执行"落到两条真实路径上，并把三态文案交给 UI。
// 边界：不实现任一执行主体（daemon 路径在 useDaemonSync、浏览器路径在 useChangeSetSync），
//       只做选择、切换与状态归一。
// 纪律：切换执行主体必须由用户显式确认（FR-D-02）；这里不自动切。

import { computed, ref } from 'vue'

import {
  SYNC_EXECUTORS,
  describeSyncUiState,
  resolveExecutor
} from './syncExecutor.js'

/**
 * @param {object} options
 * @param {object} options.daemonSync   useDaemonSync 的返回值
 * @param {object} options.browserSync  useChangeSetSync 的返回值
 * @param {Function} options.daemonAvailable  返回该 workspace 是否有在线设备（异步）
 * @param {Function} [options.confirm] 用户确认回调 (message, decision) => Promise<boolean|'daemon'|'browser'>；
 *   未提供时 fail closed 返回 false，避免无头/拦截环境下调用阻塞性原生确认弹窗。
 * @param {Function} [options.notify]  提示通道 { info, warning }
 */
export function useSyncExecutorRouter(options = {}) {
  const daemonSync = options.daemonSync
  const browserSync = options.browserSync
  const notify = options.notify ?? { info: () => {}, warning: () => {} }
  const confirmFn = typeof options.confirm === 'function'
    ? options.confirm
    : async () => false

  // 用户显式选择过的执行主体。null = 没选过。
  const preference = ref(null)
  const daemonOnline = ref(false)
  const deciding = ref(false)

  const decision = computed(() => resolveExecutor({
    preference: preference.value,
    daemonAvailable: daemonOnline.value,
    browserAvailable: Boolean(browserSync?.browserAvailable?.value)
  }))

  /** 刷新"该 workspace 是否有在线设备"。由调用方在挂载/切换项目时调用。 */
  async function refreshDaemonAvailability() {
    if (typeof options.daemonAvailable !== 'function') {
      daemonOnline.value = false
      return false
    }
    try {
      daemonOnline.value = Boolean(await options.daemonAvailable())
    } catch {
      // 探测失败按离线处理：宁可让用户看到"设备离线"，也不要假装在线然后同步超时。
      daemonOnline.value = false
    }
    return daemonOnline.value
  }

  /**
   * 选定执行主体并执行一次同步。
   *
   * @param {number|string} projectId
   * @param {object} [runOptions]
   * @param {string} [runOptions.policy] 浏览器路径的冲突策略。**必须由调用方显式给安全默认值**，
   *   不能在这里兜底：这里兜底会让"哪次用了什么策略"从调用点看不出来，而它决定会不会覆盖本地文件。
   * @returns {Promise<{executor: 'daemon'|'browser'|null, outcome?: object, cancelled?: boolean}>}
   */
  async function run(projectId, runOptions = {}) {
    deciding.value = true
    try {
      await refreshDaemonAvailability()
      let current = decision.value
      if (current.needsDecision) {
        const choice = await confirmFn(current.message ?? '需要确认使用哪种方式同步到本地。', current)
        if (!choice) return { executor: null, cancelled: true }
        // 用户刚确认过，所以这一次的主体切换是"可见地发生"的。
        // 注意不能写 preference 后递归调用：递归会再次走 refreshDaemonAvailability，
        // 把刚确认的决定重新判成 needsDecision（用户会被连问两次）。
        const chosenPreference = (choice === SYNC_EXECUTORS.DAEMON || choice === SYNC_EXECUTORS.BROWSER)
          ? choice
          : (daemonOnline.value ? SYNC_EXECUTORS.DAEMON : SYNC_EXECUTORS.BROWSER)
        current = resolveExecutor({
          preference: chosenPreference,
          daemonAvailable: daemonOnline.value,
          browserAvailable: Boolean(browserSync?.browserAvailable?.value)
        })
        if (current.needsDecision) {
          // 确认后仍不可行：说明用户确认的那个主体在当前环境跑不了（例如浏览器不支持）。
          return { executor: null, cancelled: true, reason: current.reason }
        }
      }
      if (current.executor === SYNC_EXECUTORS.DAEMON) {
        preference.value = SYNC_EXECUTORS.DAEMON
        const outcome = await daemonSync.trigger(projectId)
        if (outcome?.queued) notify.info('设备离线，已排队；设备上线后自动同步')
        return { executor: SYNC_EXECUTORS.DAEMON, outcome }
      }
      preference.value = SYNC_EXECUTORS.BROWSER
      if (current.firstUseBrowser) notify.info('当前使用浏览器同步（较慢）')
      const outcome = await browserSync.run({ policy: runOptions.policy })
      return { executor: SYNC_EXECUTORS.BROWSER, outcome }
    } finally {
      deciding.value = false
    }
  }

  /** 用户主动切换执行主体（面板上的"切回桌面端"/"改用浏览器"）。 */
  function switchTo(executor) {
    preference.value = executor
  }

  /** 三态之一 + 文案。queued 只在 daemon 路径有意义。 */
  const uiState = computed(() => describeSyncUiState({
    executor: preference.value,
    busy: Boolean(daemonSync?.busy?.value || browserSync?.busy?.value),
    queued: Boolean(daemonSync?.queued?.value)
  }))

  /** 当前是否在 daemon 模式（决定把哪个进度视图喂给面板）。 */
  const usingDaemon = computed(() => preference.value === SYNC_EXECUTORS.DAEMON)

  /** 归一后的进度视图：两条路径形状一致，面板不必分支。 */
  const progressView = computed(() => (
    usingDaemon.value ? daemonSync?.progressView?.value ?? null : browserSync?.progress?.value ?? null
  ))

  const busy = computed(() => Boolean(daemonSync?.busy?.value || browserSync?.busy?.value))

  function stop() {
    daemonSync?.stop?.()
    // 浏览器路径的中止由面板上的"中止本次同步"负责（它会走 cancel）。
  }

  return {
    preference,
    decision,
    daemonOnline,
    deciding,
    uiState,
    usingDaemon,
    progressView,
    busy,
    run,
    switchTo,
    refreshDaemonAvailability,
    stop
  }
}
