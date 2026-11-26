// 唯一职责：设备展示、配对码过期计算与操作可用性的纯函数投影。
// 边界：纯函数，无副作用、无定时器、无网络调用。

import { DEVICE_STATUS, PAIR_CODE_FALLBACK_TTL_SECONDS } from '../../constants/device.js'

/**
 * 解析配对码的过期毫秒时间戳。
 *
 * 兼容两种响应契约：
 * 1. `expiresAt`（ISO 时间字符串或毫秒/秒时间戳）
 * 2. `expiresInSeconds`（后端 DeviceController.issuePairCode 实际返回字段）
 */
export function parsePairCodeExpiryMs(data, nowMs = Date.now()) {
  const baseNow = Number.isFinite(Number(nowMs)) ? Number(nowMs) : Date.now()
  if (data && data.expiresAt != null && data.expiresAt !== '') {
    if (typeof data.expiresAt === 'number' && Number.isFinite(data.expiresAt)) {
      return data.expiresAt < 1e12 ? data.expiresAt * 1000 : data.expiresAt
    }
    const parsed = Date.parse(String(data.expiresAt))
    if (Number.isFinite(parsed)) {
      return parsed
    }
  }
  const ttlSeconds = Number(data?.expiresInSeconds)
  if (Number.isFinite(ttlSeconds) && ttlSeconds >= 0) {
    return baseNow + ttlSeconds * 1000
  }
  return baseNow + PAIR_CODE_FALLBACK_TTL_SECONDS * 1000
}

/** 计算距离过期的剩余整秒数，过期后恒为 0。 */
export function computeRemainingSeconds(expiresAtMs, nowMs = Date.now()) {
  if (!Number.isFinite(expiresAtMs) || expiresAtMs <= 0) return 0
  return Math.max(0, Math.ceil((expiresAtMs - nowMs) / 1000))
}

/** 格式化倒计时（mm:ss）。 */
export function formatCountdown(seconds) {
  const total = Math.max(0, Math.floor(Number(seconds) || 0))
  const minutes = Math.floor(total / 60)
  const secs = total % 60
  return `${String(minutes).padStart(2, '0')}:${String(secs).padStart(2, '0')}`
}

/** 格式化服务端时间字段为本地 YYYY-MM-DD HH:mm:ss；为空返回「暂无」。 */
export function formatDeviceTime(value) {
  if (!value) return '暂无'
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) {
    return String(value).replace('T', ' ').slice(0, 19) || '暂无'
  }
  const pad = (n) => String(n).padStart(2, '0')
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} `
    + `${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`
}

/** 统计待确认（pending）设备数量，用于页面提示与入口角标。 */
export function countPendingDevices(devices) {
  if (!Array.isArray(devices)) return 0
  return devices.filter(device => device?.status === DEVICE_STATUS.PENDING).length
}

/** 仅 pending 设备允许显示并执行「确认添加」。 */
export function canConfirmDevice(device) {
  return device?.status === DEVICE_STATUS.PENDING
}

/** 未吊销的设备均允许发起吊销。 */
export function canRevokeDevice(device) {
  return Boolean(device?.deviceId) && device?.status !== DEVICE_STATUS.REVOKED
}

/**
 * 列表排序：待确认（pending）最优先，其次在线 active、离线 active、已吊销。
 * 同级保持服务端既有顺序（按 boundAt 倒序）。
 */
export function sortDevicesForDisplay(devices) {
  if (!Array.isArray(devices)) return []
  const rankOf = (device) => {
    if (device?.status === DEVICE_STATUS.PENDING) return 0
    if (device?.status === DEVICE_STATUS.ACTIVE) return device?.online ? 1 : 2
    return 3
  }
  return devices
    .map((device, index) => ({ device, index, rank: rankOf(device) }))
    .sort((a, b) => (a.rank - b.rank) || (a.index - b.index))
    .map(entry => entry.device)
}
