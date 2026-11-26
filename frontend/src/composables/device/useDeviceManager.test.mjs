import assert from 'node:assert/strict'
import test from 'node:test'

import { DEVICE_DEFAULT_REVOKE_REASON, DEVICE_STATUS } from '../../constants/device.js'
import {
  canConfirmDevice,
  canRevokeDevice,
  countPendingDevices,
  parsePairCodeExpiryMs,
  sortDevicesForDisplay
} from './deviceHelpers.js'
import { useDeviceManager } from './useDeviceManager.js'

function createHarness(options = {}) {
  const calls = {
    list: 0,
    pairCode: 0,
    confirm: [],
    revoke: [],
    copied: []
  }
  const timers = []
  let clock = options.initialNow ?? 1_000_000
  let listDevices = options.devices ?? []

  const api = {
    async list() {
      calls.list += 1
      if (typeof options.onList === 'function') return options.onList(calls.list)
      return { code: 0, data: listDevices }
    },
    async pairCode() {
      calls.pairCode += 1
      return {
        code: 0,
        data: options.pairCodeResponse ?? { code: 'ABCD-1234', expiresInSeconds: 300 }
      }
    },
    async confirm(deviceId) {
      calls.confirm.push(deviceId)
      listDevices = listDevices.map(d => (
        d.deviceId === deviceId ? { ...d, status: DEVICE_STATUS.ACTIVE } : d
      ))
      return { code: 0, data: listDevices.find(d => d.deviceId === deviceId) }
    },
    async revoke(deviceId, reason) {
      calls.revoke.push({ deviceId, reason })
      listDevices = listDevices.map(d => (
        d.deviceId === deviceId ? { ...d, status: DEVICE_STATUS.REVOKED, revokeReason: reason } : d
      ))
      return { code: 0, data: listDevices.find(d => d.deviceId === deviceId) }
    }
  }

  const manager = useDeviceManager({
    api,
    now: () => clock,
    setTimer: (fn, ms) => {
      const entry = { id: timers.length + 1, fn, ms, fired: false, cleared: false }
      timers.push(entry)
      return entry.id
    },
    clearTimer: (handle) => {
      const entry = timers.find(item => item.id === handle)
      if (entry) entry.cleared = true
    },
    pollIntervalMs: options.pollIntervalMs ?? 4000,
    countdownTickMs: options.countdownTickMs ?? 1000,
    copyText: async (text) => {
      calls.copied.push(text)
    },
    notify: { success() {}, error() {}, warning() {}, info() {} }
  })

  function activeTimers() {
    return timers.filter(entry => !entry.fired && !entry.cleared)
  }

  async function stepTimer(advanceMs) {
    clock += advanceMs
    const pending = activeTimers()[0]
    assert.ok(pending, '应存在待触发的单一定时器')
    pending.fired = true
    await pending.fn()
  }

  return {
    manager,
    calls,
    timers,
    activeTimers,
    stepTimer,
    setNow(value) { clock = value },
    setDevices(next) { listDevices = next }
  }
}

test('配对码倒计时到期后显示「重新生成」，且复制按钮不可用', async () => {
  const h = createHarness({
    pairCodeResponse: { code: 'WXYZ-6789', expiresInSeconds: 3 }
  })
  await h.manager.start()
  assert.equal(h.manager.pairActionLabel.value, '添加设备')
  assert.equal(h.manager.canCopyPairCode.value, false)

  await h.manager.issuePairCode()
  assert.equal(h.manager.pairCode.value, 'WXYZ-6789')
  assert.equal(h.manager.pairCodeRemainingSeconds.value, 3)
  assert.equal(h.manager.pairCodeExpired.value, false)
  assert.equal(h.manager.canCopyPairCode.value, true)
  assert.equal(h.manager.pairActionLabel.value, '再生成一个')
  assert.equal(await h.manager.copyPairCode(), true)
  assert.deepEqual(h.calls.copied, ['WXYZ-6789'])

  await h.stepTimer(1000)
  assert.equal(h.manager.pairCodeRemainingSeconds.value, 2)
  assert.equal(h.manager.canCopyPairCode.value, true)

  await h.stepTimer(2000)
  assert.equal(h.manager.pairCodeRemainingSeconds.value, 0)
  assert.equal(h.manager.pairCodeExpired.value, true)
  assert.equal(h.manager.pairCountdownText.value, '已过期')
  assert.equal(h.manager.pairActionLabel.value, '重新生成')
  assert.equal(h.manager.canCopyPairCode.value, false, '过期后复制按钮必须不可用')
  assert.equal(await h.manager.copyPairCode(), false, '过期后不得再复制失效的配对码')
  assert.deepEqual(h.calls.copied, ['WXYZ-6789'])

  h.manager.stop()
})

test('配对码同时兼容服务端 expiresInSeconds 与 expiresAt ISO 字段', () => {
  const baseNow = 1_700_000_000_000
  assert.equal(parsePairCodeExpiryMs({ expiresInSeconds: 300 }, baseNow), baseNow + 300_000)
  assert.equal(
    parsePairCodeExpiryMs({ expiresAt: '2026-11-25T12:05:00.000Z' }, baseNow),
    Date.parse('2026-11-25T12:05:00.000Z')
  )
})

test('确认按钮只在 pending 行出现，并正确统计待确认数与排序', async () => {
  const sample = [
    { deviceId: 'dev-revoked', status: DEVICE_STATUS.REVOKED, online: false },
    { deviceId: 'dev-active', status: DEVICE_STATUS.ACTIVE, online: true },
    { deviceId: 'dev-pending', status: DEVICE_STATUS.PENDING, online: false }
  ]
  assert.equal(canConfirmDevice(sample[0]), false)
  assert.equal(canConfirmDevice(sample[1]), false)
  assert.equal(canConfirmDevice(sample[2]), true)
  assert.equal(canRevokeDevice(sample[0]), false)
  assert.equal(canRevokeDevice(sample[1]), true)
  assert.equal(canRevokeDevice(sample[2]), true)
  assert.equal(countPendingDevices(sample), 1)
  assert.deepEqual(
    sortDevicesForDisplay(sample).map(item => item.deviceId),
    ['dev-pending', 'dev-active', 'dev-revoked']
  )

  const h = createHarness({ devices: sample })
  await h.manager.start()
  assert.equal(h.manager.pendingCount.value, 1)
  await h.manager.confirmDevice('dev-pending')
  assert.deepEqual(h.calls.confirm, ['dev-pending'])
  assert.equal(h.manager.pendingCount.value, 0)

  h.manager.stop()
})

test('吊销二次确认被取消时不调用接口，确认后才带原因吊销', async () => {
  const target = { deviceId: 'dev-1', deviceName: 'MyPC', hostname: 'MY-HOST', status: DEVICE_STATUS.ACTIVE, online: true }
  const h = createHarness({ devices: [target] })
  await h.manager.start()

  h.manager.requestRevoke(target)
  assert.equal(h.manager.revokeTarget.value.deviceId, 'dev-1')
  assert.equal(h.calls.revoke.length, 0, '打开二次确认弹窗本身不得直接吊销')

  h.manager.cancelRevoke()
  assert.equal(h.manager.revokeTarget.value, null)
  assert.equal(h.calls.revoke.length, 0, '取消二次确认时绝不能调用吊销接口')

  h.manager.requestRevoke(target)
  h.manager.revokeReason.value = '   '
  await h.manager.confirmRevoke()
  assert.deepEqual(h.calls.revoke, [{ deviceId: 'dev-1', reason: DEVICE_DEFAULT_REVOKE_REASON }])
  assert.equal(h.manager.revokeTarget.value, null)

  h.manager.stop()
})

test('单一轮询定时器在卸载 stop() 后被 clear，之后不再轮询', async () => {
  let resolveInFlight
  let listCount = 0
  const h = createHarness({
    pollIntervalMs: 4000,
    countdownTickMs: 1000,
    onList: (count) => {
      listCount = count
      if (count === 2) {
        return new Promise(resolve => { resolveInFlight = resolve })
      }
      return { code: 0, data: [] }
    }
  })

  await h.manager.start()
  assert.equal(h.calls.list, 1)
  assert.equal(h.activeTimers().length, 1, '启动后应且仅有一个轮询定时器')

  // 生成配对码后仍只维护同一条定时器链路（不新增第二个定时器）
  await h.manager.issuePairCode()
  assert.equal(h.activeTimers().length, 1, '生成配对码不得再起第二个定时器')

  // 前进 1s：只刷新倒计时，不额外请求列表
  await h.stepTimer(1000)
  assert.equal(h.calls.list, 1)
  assert.equal(h.activeTimers().length, 1)

  // 前进到 4s：触发第 2 次列表轮询（保持在飞）
  h.setNow(1_004_000)
  const pending = h.activeTimers()[0]
  pending.fired = true
  const inFlightTick = pending.fn()
  assert.equal(listCount, 2)

  // 组件卸载调用 stop()：即使之前排定的或刚结束的请求完成，都不允许再排定新定时器
  h.manager.stop()
  resolveInFlight({ code: 0, data: [] })
  await inFlightTick
  assert.equal(h.activeTimers().length, 0, 'stop 后所有定时器必须被清掉')
  assert.equal(h.timers.every(entry => entry.fired || entry.cleared), true)

  // 再从头走一次常规稳态 stop() 路径，直接断言 clearTimer 被调用
  const h2 = createHarness({ pollIntervalMs: 4000 })
  await h2.manager.start()
  assert.equal(h2.activeTimers().length, 1)
  h2.manager.stop()
  assert.equal(h2.activeTimers().length, 0)
  assert.equal(h2.timers[0].cleared, true, '卸载时必须通过 clearTimer 清除定时器')
})
