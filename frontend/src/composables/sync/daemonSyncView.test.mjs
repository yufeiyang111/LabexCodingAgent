import assert from 'node:assert/strict'
import test from 'node:test'

import { buildDaemonProgressView, isDaemonActivePhase, isDaemonTerminalPhase } from './daemonSyncView.js'
import { SYNC_STATES } from './syncSessionState.js'

// 纯函数：云端 status → 进度视图。数字必须原样来自 daemon，不得估算（FR-P-03）。

test('进行中的进度原样透传 daemon 的 applied/total/currentPath', () => {
  const view = buildDaemonProgressView({
    phase: 'delivering', progressPhase: 'applying', applied: 12, total: 73,
    currentPath: 'src/app.js', conflicts: 1, skipped: 2
  }, { startedAt: 1000, now: 2000 })
  assert.equal(view.state, SYNC_STATES.APPLYING)
  assert.equal(view.done, 12)
  assert.equal(view.total, 73)
  assert.equal(view.percent, 16)
  assert.equal(view.currentPath, 'src/app.js')
  assert.equal(view.conflicts, 1)
  assert.equal(view.skipped, 2)
  assert.equal(view.indeterminate, false)
})

test('pulling 阶段分母未知时是不确定态，不是 0%', () => {
  const view = buildDaemonProgressView({ phase: 'pulling', progressPhase: 'pulling', applied: 0, total: 0 })
  assert.equal(view.state, SYNC_STATES.SCANNING)
  assert.equal(view.indeterminate, true)
  assert.equal(view.percent, 0)
  assert.equal(view.currentPath, null)
})

test('verifying 映射到 planning，会话相位仍为 delivering', () => {
  const view = buildDaemonProgressView({ phase: 'delivering', progressPhase: 'verifying', total: 5, applied: 0 })
  assert.equal(view.state, SYNC_STATES.PLANNING)
  assert.equal(view.indeterminate, false)
})

test('applied 是终态且 complete', () => {
  const view = buildDaemonProgressView({ phase: 'applied', applied: 73, total: 73, complete: true })
  assert.equal(view.state, SYNC_STATES.DONE)
  assert.equal(view.percent, 100)
  assert.equal(view.complete, true)
  assert.equal(isDaemonTerminalPhase('applied'), true)
  assert.equal(isDaemonActivePhase('applied'), false)
})

test('failed 带错误信息', () => {
  const view = buildDaemonProgressView({ phase: 'failed', error: '下发失败：设备连接不可写' })
  assert.equal(view.state, SYNC_STATES.FAILED)
  assert.equal(view.error, '下发失败：设备连接不可写')
})

test('排队时状态回到 idle 且 queued=true——面板据此显示「已排队」而不是「进行中」', () => {
  const view = buildDaemonProgressView({ phase: 'notified' }, { queued: true })
  assert.equal(view.state, SYNC_STATES.IDLE)
  assert.equal(view.queued, true)
  assert.equal(view.busy, undefined)
})

test('applied 超过 total 时夹到 total，不出现 >100%', () => {
  const view = buildDaemonProgressView({ phase: 'delivering', progressPhase: 'applying', applied: 80, total: 73 })
  assert.equal(view.done, 73)
  assert.equal(view.percent, 100)
})

test('剩余时间只在写过至少一个文件后才有值', () => {
  const none = buildDaemonProgressView({ phase: 'delivering', progressPhase: 'applying', applied: 0, total: 10 }, { startedAt: 1000, now: 3000 })
  assert.equal(none.remainingMs, null)
  const some = buildDaemonProgressView({ phase: 'delivering', progressPhase: 'applying', applied: 5, total: 10 }, { startedAt: 1000, now: 3000 })
  assert.equal(some.remainingMs, 2000)
})

test('终态之后 progressPhase 不得把状态拉回 applying', () => {
  const view = buildDaemonProgressView({ phase: 'applied', progressPhase: 'applying', applied: 73, total: 73 })
  assert.equal(view.state, SYNC_STATES.DONE)
  assert.equal(view.currentPath, null)
})

test('batch_complete 是活跃相位，保持轮询直到 applied', () => {
  assert.equal(isDaemonActivePhase('batch_complete'), true)
  assert.equal(isDaemonTerminalPhase('batch_complete'), false)
  const view = buildDaemonProgressView({ phase: 'batch_complete', applied: 0, total: 0 })
  assert.equal(view.state, SYNC_STATES.APPLYING)
  assert.equal(view.indeterminate, true)
})
