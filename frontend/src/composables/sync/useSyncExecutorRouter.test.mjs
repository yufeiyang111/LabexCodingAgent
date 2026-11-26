import assert from 'node:assert/strict'
import { ref } from 'vue'
import test from 'node:test'

import { SYNC_EXECUTORS } from './syncExecutor.js'
import { useSyncExecutorRouter } from './useSyncExecutorRouter.js'

// 路由层的职责：选主体、切换、归一状态。所有外部依赖（两条同步路径、确认框）都是替身。

function createHarness(overrides = {}) {
  const calls = { daemon: 0, browser: 0, confirm: 0 }
  // 设备在线状态放在可变容器里：测试要能模拟"用着用着掉线了"。
  const availability = { online: overrides.daemonOnline ?? true }
  const daemonSync = {
    busy: ref(false),
    queued: ref(false),
    progressView: ref(null),
    async trigger() { calls.daemon++; return { queued: false, inProgress: false } },
    stop() {}
  }
  const browserSync = {
    busy: ref(false),
    browserAvailable: ref(true),
    progress: ref(null),
    async run() { calls.browser++; return { state: 'done' } }
  }
  const router = useSyncExecutorRouter({
    daemonSync,
    browserSync,
    daemonAvailable: async () => availability.online,
    confirm: async () => { calls.confirm++; return overrides.confirmResult ?? true },
    notify: { info: () => {}, warning: () => {} }
  })
  return { router, daemonSync, browserSync, calls, availability }
}

test('用户确认后走 daemon 路径', async () => {
  const h = createHarness({ daemonOnline: true, confirmResult: true })
  const result = await h.router.run(42)
  assert.equal(result.executor, SYNC_EXECUTORS.DAEMON)
  assert.equal(h.calls.daemon, 1)
  assert.equal(h.calls.browser, 0)
  assert.equal(h.calls.confirm, 1, '两者都可用时首次必须让用户确认一次')
})

test('用户拒绝确认 → 什么都不执行', async () => {
  const h = createHarness({ daemonOnline: true, confirmResult: false })
  const result = await h.router.run(42)
  assert.equal(result.cancelled, true)
  assert.equal(result.executor, null)
  assert.equal(h.calls.daemon, 0)
  assert.equal(h.calls.browser, 0)
})

test('只有浏览器可用（daemon 离线）→ 走浏览器并标记降级', async () => {
  const h = createHarness({ daemonOnline: false })
  const result = await h.router.run(42)
  assert.equal(result.executor, SYNC_EXECUTORS.BROWSER)
  assert.equal(h.calls.browser, 1)
  assert.equal(h.router.uiState.value.state, 'degraded')
})

test('选了 daemon 之后设备掉线 → 不自动切浏览器，而是要用户确认', async () => {
  const h = createHarness({ daemonOnline: true, confirmResult: true })
  await h.router.run(42)
  assert.equal(h.router.preference.value, SYNC_EXECUTORS.DAEMON)

  // 设备掉线
  h.availability.online = false
  h.router.preference.value = SYNC_EXECUTORS.DAEMON
  const before = h.calls.browser
  const confirmed = await h.router.run(42)
  assert.equal(h.calls.browser, before + 1, '确认之后才走浏览器')
  assert.equal(confirmed.executor, SYNC_EXECUTORS.BROWSER)
  assert.equal(h.calls.confirm, 2, '掉线后必须再问一次，不能沿用上次的确认')
})

test('明确选了浏览器 → 即使 daemon 在线也不抢', async () => {
  const h = createHarness({ daemonOnline: true })
  h.router.switchTo(SYNC_EXECUTORS.BROWSER)
  h.router.daemonOnline.value = true
  const result = await h.router.run(42)
  assert.equal(result.executor, SYNC_EXECUTORS.BROWSER)
  assert.equal(h.calls.daemon, 0)
})

test('daemon 排队时状态是 queued，且不进 done', async () => {
  const h = createHarness({ daemonOnline: true, confirmResult: true })
  h.daemonSync.trigger = async () => {
    h.daemonSync.queued.value = true
    return { queued: true }
  }
  await h.router.run(42)
  assert.equal(h.router.uiState.value.state, 'queued')
  assert.equal(h.router.uiState.value.label, '设备离线，已排队；设备上线后自动同步')
})

test('进度视图按当前主体归一', async () => {
  const h = createHarness({ daemonOnline: true, confirmResult: true })
  h.daemonSync.progressView.value = { done: 3, total: 10 }
  h.browserSync.progress.value = { done: 1, total: 2 }
  await h.router.run(42)
  assert.deepEqual(h.router.progressView.value, { done: 3, total: 10 })

  h.router.switchTo(SYNC_EXECUTORS.BROWSER)
  assert.deepEqual(h.router.progressView.value, { done: 1, total: 2 })
})

test('探测在线状态失败 → 按离线处理，不假装在线', async () => {
  const router = useSyncExecutorRouter({
    daemonSync: { busy: ref(false), queued: ref(false), progressView: ref(null), trigger: async () => ({}), stop() {} },
    browserSync: { busy: ref(false), browserAvailable: ref(true), progress: ref(null), run: async () => ({}) },
    daemonAvailable: async () => { throw new Error('探测失败') },
    confirm: async () => true
  })
  const online = await router.refreshDaemonAvailability()
  assert.equal(online, false)
})

test('首次两者都可用时可显式选择浏览器，且未注入 confirm 时 fail closed', async () => {
  const h = createHarness({ daemonOnline: true, confirmResult: 'browser' })
  assert.equal(h.router.uiState.value.state, null)
  const result = await h.router.run(42)
  assert.equal(result.executor, SYNC_EXECUTORS.BROWSER)
  assert.equal(h.calls.browser, 1)
  assert.equal(h.calls.daemon, 0)

  const noConfirmRouter = useSyncExecutorRouter({
    daemonSync: h.daemonSync,
    browserSync: h.browserSync,
    daemonAvailable: async () => true
  })
  const blocked = await noConfirmRouter.run(42)
  assert.equal(blocked.cancelled, true)
  assert.equal(blocked.executor, null)
})

test('daemon 完成后不再误显示正在同步', async () => {
  const h = createHarness({ daemonOnline: true, confirmResult: true })
  await h.router.run(42)
  assert.equal(h.router.preference.value, SYNC_EXECUTORS.DAEMON)
  assert.equal(h.router.uiState.value.state, null)
})
