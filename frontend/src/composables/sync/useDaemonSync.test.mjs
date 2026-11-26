import assert from 'node:assert/strict'
import test from 'node:test'

import { SYNC_STATES } from './syncSessionState.js'
import { useDaemonSync } from './useDaemonSync.js'

// 接线层：触发 → 轮询 → 终态停轮询。定时器与时钟全部注入，测试不依赖真实时间。

function createHarness(responses, options = {}) {
  const calls = { trigger: 0, status: 0 }
  const timers = []
  let clock = 1000
  const api = {
    async trigger() {
      calls.trigger++
      return { code: 0, data: responses.trigger ?? {} }
    },
    async status() {
      const index = Math.min(calls.status, responses.statuses.length - 1)
      calls.status++
      return { code: 0, data: responses.statuses[index] }
    }
  }
  const sync = useDaemonSync({
    api,
    pollIntervalMs: 500,
    now: () => clock,
    setTimer: (fn, ms) => { timers.push({ fn, ms }); return timers.length },
    clearTimer: (handle) => { timers[handle - 1].cleared = true },
    ...options
  })
  return {
    sync, calls, timers,
    async advance() {
      clock += 500
      const pending = timers.find((entry) => !entry.fired && !entry.cleared)
      assert.ok(pending, '应有一个待触发的轮询定时器')
      pending.fired = true
      await pending.fn()
    }
  }
}

test('触发后轮询，直到终态停止', async () => {
  const h = createHarness({
    trigger: { queued: false, inProgress: false },
    statuses: [
      { phase: 'notified', applied: 0, total: 0 },
      { phase: 'delivering', progressPhase: 'applying', applied: 12, total: 73, currentPath: 'src/app.js' },
      { phase: 'applied', applied: 73, total: 73, complete: true, conflicts: 0, skipped: 2 }
    ]
  })
  const outcome = await h.sync.trigger(42)
  assert.equal(outcome.queued, false)
  assert.equal(h.calls.status, 1, '触发后立刻轮询一次')
  assert.equal(h.sync.busy.value, true)
  assert.equal(h.sync.progressView.value.state, SYNC_STATES.SCANNING)

  await h.advance()
  assert.equal(h.sync.progressView.value.done, 12)
  assert.equal(h.sync.progressView.value.currentPath, 'src/app.js')
  // 触发后第一次轮询是立即发生的；定时器只在还有下一页时排。
  assert.equal(h.timers.filter((entry) => entry.fired).length, 1)
  assert.equal(h.timers.filter((entry) => !entry.fired && !entry.cleared).length, 1)

  await h.advance()
  assert.equal(h.sync.progressView.value.state, SYNC_STATES.DONE)
  assert.equal(h.sync.progressView.value.complete, true)
  assert.equal(h.sync.busy.value, false)
  assert.equal(h.timers.filter((entry) => !entry.fired && !entry.cleared).length, 0, '终态后不再排定轮询')
})

test('设备离线：触发返回 queued，不轮询', async () => {
  const h = createHarness({ trigger: { queued: true }, statuses: [] })
  const outcome = await h.sync.trigger(42)
  assert.equal(outcome.queued, true)
  assert.equal(h.sync.queued.value, true)
  assert.equal(h.calls.status, 0, '排队时没有东西可轮询')
  assert.equal(h.sync.busy.value, false)
  assert.equal(h.sync.progressView.value.queued, true)
})

test('接口失败：显式失败并停止，不假装成功', async () => {
  const h = createHarness({ trigger: { queued: false }, statuses: [] })
  h.sync.stop()
  const failing = useDaemonSync({
    api: {
      async trigger() { throw new Error('网络异常') },
      async status() { throw new Error('不该被调用') }
    },
    setTimer: () => 1,
    clearTimer: () => {}
  })
  const outcome = await failing.trigger(42)
  assert.equal(outcome.error, '网络异常')
  assert.equal(failing.busy.value, false)
  assert.equal(failing.progressView.value.state, SYNC_STATES.FAILED)
  assert.equal(failing.progressView.value.error, '网络异常')
})

test('轮询中途失败也停止', async () => {
  let statusCalls = 0
  const sync = useDaemonSync({
    api: {
      async trigger() { return { code: 0, data: { queued: false } } },
      async status() {
        statusCalls++
        if (statusCalls === 1) return { code: 0, data: { phase: 'delivering', applied: 1, total: 5 } }
        throw new Error('登录已失效')
      }
    },
    pollIntervalMs: 500,
    setTimer: (fn) => { sync.__pending = fn; return 1 },
    clearTimer: () => {}
  })
  await sync.trigger(42)
  assert.equal(sync.busy.value, true)
  await sync.__pending()
  assert.equal(sync.progressView.value.state, SYNC_STATES.FAILED)
  assert.equal(sync.progressView.value.error, '登录已失效')
  assert.equal(sync.busy.value, false)
})

test('stop 停止轮询但保留已有状态', async () => {
  const h = createHarness({
    trigger: { queued: false },
    statuses: [{ phase: 'delivering', progressPhase: 'applying', applied: 3, total: 10 }]
  })
  await h.sync.trigger(42)
  h.sync.stop()
  assert.equal(h.sync.busy.value, false)
  assert.equal(h.sync.progressView.value.done, 3)
  assert.equal(h.timers.filter((entry) => !entry.cleared).length, 0, '待触发定时器应被清掉')
})
