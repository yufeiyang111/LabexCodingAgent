import assert from 'node:assert/strict'
import test from 'node:test'

import {
  SYNC_EXECUTORS,
  SYNC_UI_COPY,
  SYNC_UI_STATES,
  describeSyncUiState,
  isDegraded,
  isNotStarted,
  resolveExecutor
} from './syncExecutor.js'

// FR-D-01~03 的核心：选谁执行、以及"绝不自动切换"。

test('装过 daemon 且在线、浏览器不支持 → 直接用 daemon', () => {
  const r = resolveExecutor({ preference: null, daemonAvailable: true, browserAvailable: false })
  assert.equal(r.executor, SYNC_EXECUTORS.DAEMON)
  assert.equal(r.needsDecision, false)
})

test('只有浏览器可用 → 用浏览器，但要求 UI 说明这是慢路径', () => {
  const r = resolveExecutor({ preference: null, daemonAvailable: false, browserAvailable: true })
  assert.equal(r.executor, SYNC_EXECUTORS.BROWSER)
  assert.equal(r.firstUseBrowser, true, '首次就走浏览器必须能被 UI 标注出来')
})

test('两者都可用且用户没选过 → 必须让用户决定，不得替他选', () => {
  const r = resolveExecutor({ preference: null, daemonAvailable: true, browserAvailable: true })
  assert.equal(r.executor, null)
  assert.equal(r.needsDecision, true)
  assert.equal(r.reason, 'first-use-choose')
})

test('用户选了 daemon 但 daemon 离线 → 不自动降级（FR-D-02 的核心）', () => {
  const r = resolveExecutor({ preference: SYNC_EXECUTORS.DAEMON, daemonAvailable: false, browserAvailable: true })
  assert.equal(r.executor, null, '不得返回 browser：那会在用户不知情时换写盘路径')
  assert.equal(r.needsDecision, true)
  assert.equal(r.reason, 'daemon-offline-must-confirm')
  assert.ok(r.message.includes('手动切换'))
})

test('用户选了浏览器 → 即使 daemon 在线也不抢', () => {
  const r = resolveExecutor({ preference: SYNC_EXECUTORS.BROWSER, daemonAvailable: true, browserAvailable: true })
  assert.equal(r.executor, SYNC_EXECUTORS.BROWSER)
  assert.equal(r.needsDecision, false)
})

test('用户选了浏览器但浏览器不支持 → 需要确认后再切 daemon', () => {
  const r = resolveExecutor({ preference: SYNC_EXECUTORS.BROWSER, daemonAvailable: true, browserAvailable: false })
  assert.equal(r.executor, null)
  assert.equal(r.needsDecision, true)
})

test('两者都不可用 → 明确报不支持', () => {
  const r = resolveExecutor({ preference: null, daemonAvailable: false, browserAvailable: false })
  assert.equal(r.executor, null)
  assert.equal(r.reason, 'unsupported')
  assert.ok(r.message.includes('不支持'))
})

test('三态文案就是需求原文，不得改写', () => {
  assert.equal(SYNC_UI_COPY.running, '正在同步…')
  assert.equal(SYNC_UI_COPY.queued, '设备离线，已排队；设备上线后自动同步')
  assert.equal(SYNC_UI_COPY.degraded, '当前使用浏览器同步（较慢）')
})

test('排队优先于进行中：排队时 daemon 没在写盘，报「正在同步」会让用户白等', () => {
  const r = describeSyncUiState({ executor: SYNC_EXECUTORS.DAEMON, busy: true, queued: true })
  assert.equal(r.state, SYNC_UI_STATES.QUEUED)
  assert.equal(r.label, SYNC_UI_COPY.queued)
  assert.equal(isNotStarted(r.state), true, '排队态不得显示任何完成度')
})

test('浏览器执行 → 降级态，且带「较慢」字样', () => {
  const r = describeSyncUiState({ executor: SYNC_EXECUTORS.BROWSER, busy: true, queued: false })
  assert.equal(r.state, SYNC_UI_STATES.DEGRADED)
  assert.ok(r.label.includes('较慢'))
  assert.equal(isDegraded(r.state), true)
})

test('daemon 正常执行 → 进行中', () => {
  const r = describeSyncUiState({ executor: SYNC_EXECUTORS.DAEMON, busy: true, queued: false })
  assert.equal(r.state, SYNC_UI_STATES.RUNNING)
  assert.equal(r.label, SYNC_UI_COPY.running)
  assert.equal(isDegraded(r.state), false)
  assert.equal(isNotStarted(r.state), false)
})

test('三态互斥：同一输入只可能得到一个状态', () => {
  const combos = [
    { executor: SYNC_EXECUTORS.DAEMON, busy: true, queued: true },
    { executor: SYNC_EXECUTORS.DAEMON, busy: true, queued: false },
    { executor: SYNC_EXECUTORS.BROWSER, busy: true, queued: false }
  ]
  const seen = combos.map(combo => describeSyncUiState(combo).state)
  assert.deepEqual(seen, [SYNC_UI_STATES.QUEUED, SYNC_UI_STATES.RUNNING, SYNC_UI_STATES.DEGRADED])
})

test('未开始或 daemon 已空闲时不误报正在同步', () => {
  assert.deepEqual(describeSyncUiState({ executor: null, busy: false, queued: false }), { state: null, label: '' })
  assert.deepEqual(describeSyncUiState({ executor: SYNC_EXECUTORS.DAEMON, busy: false, queued: false }), { state: null, label: '' })
  assert.deepEqual(describeSyncUiState({ executor: SYNC_EXECUTORS.BROWSER, busy: false, queued: false }), {
    state: SYNC_UI_STATES.DEGRADED,
    label: SYNC_UI_COPY.degraded
  })
})
