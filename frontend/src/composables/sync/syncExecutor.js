// 唯一职责：决定"这次同步由谁执行"，并给出 UI 必须显示的那句话（FR-D-01~03）。
// 边界：纯函数 + 一个可变偏好读取；不发起网络、不写文件、不轮询。
// 纪律：**绝不自动切换执行主体**。daemon 掉线时返回 needsDecision，由用户点一次才算降级。

/** 执行主体。 */
export const SYNC_EXECUTORS = Object.freeze({
  /** 桌面端 daemon 写盘（快）。 */
  DAEMON: 'daemon',
  /** 浏览器 File System Access 写盘（慢，但不需要装东西）。 */
  BROWSER: 'browser'
})

/** FR-D-03 的三态。文案固定，不得混用。 */
export const SYNC_UI_STATES = Object.freeze({
  RUNNING: 'running',
  QUEUED: 'queued',
  DEGRADED: 'degraded'
})

/**
 * 三态文案。
 *
 * 这三句是需求原文（FR-D-03 表格），不要"优化"措辞：「已排队」与「正在同步」
 * 必须一眼能分辨，否则用户会把排队当成完成。
 */
export const SYNC_UI_COPY = Object.freeze({
  running: '正在同步…',
  queued: '设备离线，已排队；设备上线后自动同步',
  degraded: '当前使用浏览器同步（较慢）'
})

/**
 * 解析本次由谁执行。
 *
 * @param {object} input
 * @param {'daemon'|'browser'|null} input.preference 用户显式选择过的执行主体；null 表示没选过
 * @param {boolean} input.daemonAvailable        该 workspace 是否有在线且已确认的设备
 * @param {boolean} input.browserAvailable       当前浏览器是否支持目录写入
 * @returns {{executor: 'daemon'|'browser'|null, needsDecision: boolean, reason: string}}
 *
 * 规则表（顺序即优先级）：
 * 1. 用户选过 daemon 且 daemon 在线 → daemon。
 * 2. 用户选过 daemon 但 daemon 离线 → **needsDecision**，不自动降级（FR-D-02）。
 * 3. 用户选过 browser → browser（即使用户装了 daemon 也不抢）。
 * 4. 没选过：
 *    - daemon 在线且浏览器不可用 → daemon（唯一可行路径）；
 *    - daemon 在线且浏览器可用 → **needsDecision**，让用户先选一次（首次使用必须可见）；
 *    - daemon 离线且浏览器可用 → browser，但标记 firstUseBrowser，UI 要说明当前是慢路径；
 *    - 都不可用 → null + reason=unsupported。
 */
export function resolveExecutor(input = {}) {
  const preference = input.preference ?? null
  const daemonAvailable = Boolean(input.daemonAvailable)
  const browserAvailable = Boolean(input.browserAvailable)

  if (preference === SYNC_EXECUTORS.DAEMON) {
    if (daemonAvailable) {
      return { executor: SYNC_EXECUTORS.DAEMON, needsDecision: false, reason: 'daemon-selected' }
    }
    // 关键分支：这里返回 null 而不是 browser。自动切到浏览器会在用户不知情时
    // 用另一套写盘逻辑改他的文件，而两套逻辑的冲突判定虽然同源，目录却可能不是同一个。
    return {
      executor: null,
      needsDecision: true,
      reason: 'daemon-offline-must-confirm',
      message: '桌面端已离线。继续同步需要改用浏览器写盘，请确认目标目录后手动切换。'
    }
  }

  if (preference === SYNC_EXECUTORS.BROWSER) {
    if (browserAvailable) {
      return { executor: SYNC_EXECUTORS.BROWSER, needsDecision: false, reason: 'browser-selected' }
    }
    if (daemonAvailable) {
      return {
        executor: null,
        needsDecision: true,
        reason: 'browser-unsupported-must-confirm',
        message: '当前浏览器不支持写本地目录，需要改用桌面端同步。'
      }
    }
    return {
      executor: null,
      needsDecision: true,
      reason: 'unsupported',
      message: '当前浏览器不支持同步到本地（需要 Chromium 内核或安装桌面端）。'
    }
  }

  // 没选过任何主体。
  if (daemonAvailable && !browserAvailable) {
    return { executor: SYNC_EXECUTORS.DAEMON, needsDecision: false, reason: 'only-daemon-available' }
  }
  if (!daemonAvailable && browserAvailable) {
    return {
      executor: SYNC_EXECUTORS.BROWSER,
      needsDecision: false,
      reason: 'only-browser-available',
      firstUseBrowser: true
    }
  }
  if (daemonAvailable && browserAvailable) {
    return {
      executor: null,
      needsDecision: true,
      reason: 'first-use-choose',
      message: '检测到桌面端在线。用桌面端同步更快，也可以继续用浏览器写盘。'
    }
  }
  return {
    executor: null,
    needsDecision: true,
    reason: 'unsupported',
    message: '当前浏览器不支持同步到本地（需要 Chromium 内核或安装桌面端）。'
  }
}

/**
 * 把一次同步的运行时事实投影成三态之一。
 *
 * @param {object} input
 * @param {'daemon'|'browser'|null} input.executor 本次执行主体
 * @param {boolean} input.busy                是否在进行中
 * @param {boolean} input.queued              云端是否已排队（仅 daemon 模式有意义）
 * @returns {{state: 'running'|'queued'|'degraded'|null, label: string}}
 *
 * 判定顺序：排队优先于进行中——排队时 daemon 并没有在写盘，
 * 报「正在同步」会让用户一直等一个不会到来的结果；
 * 尚未开始或 daemon 已完成时返回 null，避免空闲态误报「正在同步…」。
 */
export function describeSyncUiState(input = {}) {
  if (input.queued) {
    return { state: SYNC_UI_STATES.QUEUED, label: SYNC_UI_COPY.queued }
  }
  if (input.executor === SYNC_EXECUTORS.BROWSER) {
    return { state: SYNC_UI_STATES.DEGRADED, label: SYNC_UI_COPY.degraded }
  }
  if (input.busy) {
    return { state: SYNC_UI_STATES.RUNNING, label: SYNC_UI_COPY.running }
  }
  return { state: null, label: '' }
}

/** 该状态是否属于"已经换了执行主体"（UI 用不同色调提示）。 */
export function isDegraded(state) {
  return state === SYNC_UI_STATES.DEGRADED
}

/** 该状态是否"尚未写盘"——UI 不得显示任何完成度。 */
export function isNotStarted(state) {
  return state === SYNC_UI_STATES.QUEUED
}
