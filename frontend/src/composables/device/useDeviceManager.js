// 唯一职责：设备管理页面状态编排（配对码倒计时、设备列表、确认、吊销、单一轮询定时器）。
// 边界：不直接引用 axios/fetch；定时器、时钟、剪贴板与确认回调均可注入以便无 DOM 单测。

import { computed, ref } from 'vue'

import {
  DEVICE_COUNTDOWN_TICK_MS,
  DEVICE_DEFAULT_REVOKE_REASON,
  DEVICE_POLL_INTERVAL_MS
} from '../../constants/device.js'
import {
  computeRemainingSeconds,
  countPendingDevices,
  formatCountdown,
  parsePairCodeExpiryMs,
  sortDevicesForDisplay
} from './deviceHelpers.js'

const noop = () => {}
const noopNotify = { success: noop, error: noop, warning: noop, info: noop }

function errorMessage(error) {
  return error instanceof Error ? error.message : String(error || '请求失败')
}

function defaultCopyText(text) {
  if (typeof navigator !== 'undefined' && navigator.clipboard && typeof navigator.clipboard.writeText === 'function') {
    return navigator.clipboard.writeText(text)
  }
  return Promise.reject(new Error('当前环境不支持剪贴板写入'))
}

/**
 * @param {object} options
 * @param {object} options.api            需提供 pairCode() / list() / confirm(id) / revoke(id, reason)
 * @param {() => number} [options.now]    时钟函数，默认 Date.now
 * @param {Function} [options.setTimer]   定时器调度，默认 setTimeout
 * @param {Function} [options.clearTimer] 定时器取消，默认 clearTimeout
 * @param {number} [options.pollIntervalMs] 列表轮询周期，默认 DEVICE_POLL_INTERVAL_MS
 * @param {number} [options.countdownTickMs] 配对码倒计时步长，默认 DEVICE_COUNTDOWN_TICK_MS
 * @param {Function} [options.copyText]   剪贴板写入函数
 * @param {object} [options.notify]       提示通道 { success, error, warning, info }
 */
export function useDeviceManager(options = {}) {
  const api = options.api ?? {}
  const now = typeof options.now === 'function' ? options.now : () => Date.now()
  const setTimer = options.setTimer ?? ((fn, ms) => setTimeout(fn, ms))
  const clearTimer = options.clearTimer ?? ((handle) => clearTimeout(handle))
  const pollIntervalMs = Number(options.pollIntervalMs) > 0 ? Number(options.pollIntervalMs) : DEVICE_POLL_INTERVAL_MS
  const countdownTickMs = Number(options.countdownTickMs) > 0 ? Number(options.countdownTickMs) : DEVICE_COUNTDOWN_TICK_MS
  const copyText = typeof options.copyText === 'function' ? options.copyText : defaultCopyText
  const notify = options.notify ?? noopNotify

  const devices = ref([])
  const loading = ref(false)
  const listError = ref('')
  const lastUpdatedAt = ref(0)

  const pairCode = ref('')
  const pairCodeExpiresAtMs = ref(0)
  const nowMs = ref(now())
  const issuingPairCode = ref(false)
  const pairError = ref('')
  const copied = ref(false)

  const confirmingId = ref('')
  const revokingId = ref('')
  const revokeTarget = ref(null)
  const revokeReason = ref('')

  // 全生命周期只维护这一个定时器，不在列表与配对码之间拆两个定时器。
  let pollTimer = null
  let active = false
  let lastPollAtMs = 0
  let listRequestEpoch = 0

  const sortedDevices = computed(() => sortDevicesForDisplay(devices.value))
  const pendingCount = computed(() => countPendingDevices(devices.value))
  const hasPairCode = computed(() => Boolean(pairCode.value))
  const pairCodeRemainingSeconds = computed(() => (
    hasPairCode.value ? computeRemainingSeconds(pairCodeExpiresAtMs.value, nowMs.value) : 0
  ))
  const pairCodeExpired = computed(() => hasPairCode.value && pairCodeRemainingSeconds.value <= 0)
  const canCopyPairCode = computed(() => hasPairCode.value && !pairCodeExpired.value)
  const pairActionLabel = computed(() => {
    if (!hasPairCode.value) return '添加设备'
    return pairCodeExpired.value ? '重新生成' : '再生成一个'
  })
  const pairCountdownText = computed(() => {
    if (!hasPairCode.value) return ''
    return pairCodeExpired.value ? '已过期' : formatCountdown(pairCodeRemainingSeconds.value)
  })

  function clearPollTimer() {
    if (pollTimer !== null) {
      clearTimer(pollTimer)
      pollTimer = null
    }
  }

  function computeNextDelayMs(currentNow) {
    const elapsedSincePoll = Math.max(0, currentNow - lastPollAtMs)
    const untilNextPoll = Math.max(1, pollIntervalMs - elapsedSincePoll)
    if (hasPairCode.value && !pairCodeExpired.value) {
      return Math.min(countdownTickMs, untilNextPoll)
    }
    return pollIntervalMs
  }

  function scheduleNextTick() {
    clearPollTimer()
    if (!active) return
    const delay = computeNextDelayMs(now())
    pollTimer = setTimer(() => {
      pollTimer = null
      void runTick()
    }, delay)
  }

  async function runTick() {
    if (!active) return
    const currentNow = now()
    nowMs.value = currentNow
    if (pairCodeExpired.value) copied.value = false
    if (currentNow - lastPollAtMs >= pollIntervalMs) {
      lastPollAtMs = currentNow
      await refreshDevices({ silent: true })
    }
    if (active) scheduleNextTick()
  }

  async function refreshDevices({ silent = false } = {}) {
    if (typeof api.list !== 'function') return []
    const epoch = ++listRequestEpoch
    if (!silent) loading.value = true
    try {
      const response = await api.list()
      if (epoch !== listRequestEpoch) return devices.value
      const list = Array.isArray(response?.data) ? response.data : (Array.isArray(response) ? response : [])
      devices.value = list
      listError.value = ''
      lastUpdatedAt.value = now()
      return list
    } catch (error) {
      if (epoch !== listRequestEpoch) return devices.value
      listError.value = errorMessage(error)
      return devices.value
    } finally {
      if (epoch === listRequestEpoch && !silent) loading.value = false
    }
  }

  async function start() {
    active = true
    nowMs.value = now()
    lastPollAtMs = nowMs.value
    await refreshDevices()
    if (active) scheduleNextTick()
  }

  function stop() {
    active = false
    clearPollTimer()
  }

  async function issuePairCode() {
    if (typeof api.pairCode !== 'function' || issuingPairCode.value) return null
    issuingPairCode.value = true
    pairError.value = ''
    copied.value = false
    try {
      const response = await api.pairCode()
      const data = response?.data ?? response ?? {}
      const code = String(data.code || '').trim()
      if (!code) throw new Error('服务端未返回有效的配对码')
      const currentNow = now()
      nowMs.value = currentNow
      pairCode.value = code
      pairCodeExpiresAtMs.value = parsePairCodeExpiryMs(data, currentNow)
      if (active) scheduleNextTick()
      return code
    } catch (error) {
      pairError.value = errorMessage(error)
      notify.error?.(pairError.value)
      return null
    } finally {
      issuingPairCode.value = false
    }
  }

  async function copyPairCode() {
    if (!canCopyPairCode.value) return false
    try {
      await copyText(pairCode.value)
      copied.value = true
      notify.success?.('配对码已复制')
      return true
    } catch (error) {
      notify.error?.(errorMessage(error))
      return false
    }
  }

  async function confirmDevice(deviceId) {
    if (!deviceId || typeof api.confirm !== 'function' || confirmingId.value) return false
    confirmingId.value = deviceId
    try {
      await api.confirm(deviceId)
      notify.success?.('设备已确认添加')
      await refreshDevices({ silent: true })
      return true
    } catch (error) {
      notify.error?.(errorMessage(error))
      return false
    } finally {
      confirmingId.value = ''
    }
  }

  function requestRevoke(device) {
    if (!device?.deviceId) return
    revokeTarget.value = device
    revokeReason.value = ''
  }

  function cancelRevoke() {
    revokeTarget.value = null
    revokeReason.value = ''
  }

  async function confirmRevoke() {
    const target = revokeTarget.value
    if (!target?.deviceId || typeof api.revoke !== 'function' || revokingId.value) return false
    revokingId.value = target.deviceId
    const reason = revokeReason.value.trim() || DEVICE_DEFAULT_REVOKE_REASON
    try {
      await api.revoke(target.deviceId, reason)
      revokeTarget.value = null
      revokeReason.value = ''
      notify.success?.('设备已吊销并下线')
      await refreshDevices({ silent: true })
      return true
    } catch (error) {
      notify.error?.(errorMessage(error))
      return false
    } finally {
      revokingId.value = ''
    }
  }

  return {
    devices,
    sortedDevices,
    pendingCount,
    loading,
    listError,
    lastUpdatedAt,
    pairCode,
    pairCodeExpiresAtMs,
    pairCodeRemainingSeconds,
    pairCodeExpired,
    canCopyPairCode,
    pairActionLabel,
    pairCountdownText,
    issuingPairCode,
    pairError,
    copied,
    confirmingId,
    revokingId,
    revokeTarget,
    revokeReason,
    start,
    stop,
    refreshDevices,
    issuePairCode,
    copyPairCode,
    confirmDevice,
    requestRevoke,
    cancelRevoke,
    confirmRevoke
  }
}
