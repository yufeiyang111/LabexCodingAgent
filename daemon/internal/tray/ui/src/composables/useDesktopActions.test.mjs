// 受控动作契约测试。
//
// 迁移自原 app_actions.test.mjs：同步触发防连点、202 只提示已接受、错误如实映射、
// 401 后撤销会话且不重试兑换、退出后台必须先确认。禁用原因与 capability 判定同属契约。

import assert from 'node:assert/strict'
import test from 'node:test'
import {
  baseSnapshot,
  createDeferred,
  flushMicrotasks,
  freshStateModule,
  installGlobals,
  makeJSONResponse,
} from '../test_helpers.mjs'
import { setSessionState, uiSession } from './useSession.js'

const flush = () => flushMicrotasks()

const notFound = () => makeJSONResponse(404, { code: 'not_found', message: 'x' })

test('syncDisableReason 的五种原因各自正确', async () => {
  const m = await freshStateModule()
  setSessionState('ready', ['sync', 'shutdown'])

  assert.match(
    m.syncDisableReason(baseSnapshot({ paired: false, pairedKnown: true })),
    /尚未配对/,
    '未配对',
  )
  assert.match(m.syncDisableReason(baseSnapshot({ bindings: [] })), /尚未绑定本地目录/, '无绑定')
  assert.match(
    m.syncDisableReason(
      baseSnapshot({ connectionState: 'retry', connectionLabel: '离线 · 重连中' }),
    ),
    /设备尚未在线/,
    '离线',
  )
  assert.match(
    m.syncDisableReason(
      baseSnapshot({
        syncing: true,
        activeSyncs: [{ operationId: 1, workspaceId: '42', phase: 'applying' }],
      }),
    ),
    /已有同步活动正在进行/,
    '同步中',
  )
  assert.equal(m.syncDisableReason(baseSnapshot()), '', '一切就绪时不得给出禁用原因')
})

test('凭据状态未知与能力缺失给出各自的原因，不误判为未配对', async () => {
  const m = await freshStateModule()
  setSessionState('ready', ['sync', 'shutdown'])

  assert.match(
    m.syncDisableReason(baseSnapshot({ paired: false, pairedKnown: false })),
    /凭据状态未知/,
  )
  assert.match(
    m.syncDisableReason(
      baseSnapshot({ capabilities: { sync: false, exec: false, ruleset: false } }),
    ),
    /未启用文件同步能力/,
  )

  setSessionState('readonly')
  assert.match(m.syncDisableReason(baseSnapshot()), /只读/)
})

test('权限不足时只禁用缺少权限的动作', async () => {
  const m = await freshStateModule()

  setSessionState('ready', ['sync'])
  assert.equal(m.syncDisableReason(baseSnapshot()), '')
  assert.match(m.shutdownDisableReason(), /缺少 shutdown 权限/)

  setSessionState('ready', ['shutdown'])
  assert.match(m.syncDisableReason(baseSnapshot()), /缺少 sync 权限/)
  assert.equal(m.shutdownDisableReason(), '')

  setSessionState('readonly')
  assert.match(m.shutdownDisableReason(), /只读/)
})

test('同步触发防连点，且 202 只提示已接受、不伪造同步活动', async () => {
  const m = await freshStateModule()
  setSessionState('ready', ['sync', 'shutdown'])
  const syncDef = createDeferred()
  let syncPosts = 0
  installGlobals({
    fetchImpl: async (url, init) => {
      if (url === '/api/status') return makeJSONResponse(200, baseSnapshot())
      if (url === '/api/sync') {
        syncPosts += 1
        assert.equal(init.method, 'POST')
        assert.equal(init.credentials, 'same-origin')
        assert.equal(init.headers['Content-Type'], 'application/json')
        assert.equal(init.body, '{}')
        return syncDef.promise
      }
      return notFound()
    },
  })

  await m.refreshStatus({ manual: false })
  const pending = m.triggerSync()
  await flush()

  assert.equal(syncPosts, 1)
  assert.match(m.syncDisableReason(m.uiState.snapshot), /正在发送同步请求/)
  await m.triggerSync()
  assert.equal(syncPosts, 1, '提交期间不得重复发起')
  assert.deepEqual(m.uiState.snapshot.activeSyncs, [], '不得伪造 activeSyncs')

  syncDef.resolve(
    makeJSONResponse(202, {
      accepted: true,
      completed: false,
      status: 'accepted',
      message: '同步请求已接受',
    }),
  )
  await pending
  await flush()

  assert.equal(m.uiState.syncFeedback.kind, 'accepted')
  assert.match(m.uiState.syncFeedback.message, /已接受/)
  assert.equal(m.uiState.syncFeedback.message.includes('已完成'), false)
  assert.deepEqual(m.uiState.snapshot.activeSyncs, [])
})

test('POST /api/sync 错误如实映射，401 后撤销会话且不重试兑换', async () => {
  const m = await freshStateModule()
  setSessionState('ready', ['sync', 'shutdown'])
  let nextSyncResp = makeJSONResponse(409, { code: 'sync_busy', message: '同步正在进行中，请稍候' })
  const { fetchCalls } = installGlobals({
    fetchImpl: async (url) => {
      if (url === '/api/status') return makeJSONResponse(200, baseSnapshot())
      if (url === '/api/sync') return nextSyncResp
      return notFound()
    },
  })

  await m.refreshStatus({ manual: false })
  for (const [status, code, message] of [
    [409, 'sync_busy', '同步正在进行中，请稍候'],
    [409, 'no_bindings', '尚未绑定本地目录，无法同步'],
    [409, 'not_paired', '本机尚未配对，请先运行 labex-daemon pair'],
    [503, 'device_offline', '设备当前离线，无法向云端拉取变更'],
  ]) {
    nextSyncResp = makeJSONResponse(status, { code, message })
    await m.triggerSync()
    await flush()
    assert.equal(m.uiState.syncFeedback.kind, 'danger')
    assert.match(m.uiState.syncFeedback.message, new RegExp(message.slice(0, 6)))
    assert.equal(m.uiState.syncFeedback.message.includes('已完成'), false)
  }

  nextSyncResp = makeJSONResponse(401, { code: 'session_revoked', message: 'session revoked' })
  await m.triggerSync()
  await flush()

  assert.equal(uiSession.mode, 'revoked')
  assert.match(m.syncDisableReason(m.uiState.snapshot), /重新打开/)
  assert.equal(
    fetchCalls.filter((c) => c.url === '/api/session').length,
    0,
    '会话撤销后不得重试兑换 bootstrap',
  )
})

test('退出后台只在确认后调用接口，退出中不被挂起的轮询失败覆盖', async () => {
  const m = await freshStateModule()
  setSessionState('ready', ['sync', 'shutdown'])
  const pendingPoll = createDeferred()
  let statusCalls = 0
  let shutdownPosts = 0
  let holdPoll = false
  installGlobals({
    fetchImpl: async (url, init) => {
      if (url === '/api/status') {
        statusCalls += 1
        if (holdPoll) return pendingPoll.promise
        return makeJSONResponse(200, baseSnapshot({ os: 'linux', traySupported: false }))
      }
      if (url === '/api/shutdown') {
        shutdownPosts += 1
        assert.equal(init.method, 'POST')
        assert.equal(init.credentials, 'same-origin')
        assert.equal(init.headers['Content-Type'], 'application/json')
        assert.equal(init.body, '{}')
        return makeJSONResponse(202, {
          stopping: true,
          status: 'stopping',
          message: '正在停止后台服务',
        })
      }
      return notFound()
    },
  })

  await m.refreshStatus({ manual: false })
  assert.equal(m.showsShutdownSection(m.uiState.snapshot), true)

  m.openShutdownConfirm()
  assert.equal(m.uiState.shutdownConfirmOpen, true)
  assert.equal(shutdownPosts, 0, '未确认不得调用接口')
  m.cancelShutdownConfirm()
  assert.equal(m.uiState.shutdownConfirmOpen, false)
  assert.equal(shutdownPosts, 0)

  holdPoll = true
  const inFlightPoll = m.refreshStatus({ manual: false })
  assert.equal(statusCalls, 2)

  m.openShutdownConfirm()
  await m.confirmShutdown()
  await flush()

  assert.equal(shutdownPosts, 1)
  assert.equal(m.uiState.shuttingDown, true)
  assert.equal(m.uiState.pollTimer, null, '退出后必须停止轮询')

  pendingPoll.reject(new Error('Failed to fetch'))
  await inFlightPoll
  await flush()

  assert.equal(m.uiState.shuttingDown, true)
  assert.equal(m.uiState.statusUnreachable, false, '退出中的挂起轮询失败不得误报连接错误')
  assert.equal(m.uiState.shutdownFeedback.message.includes('Failed to fetch'), false)
})

test('统计接口不可用时如实标记，不伪造统计', async () => {
  const m = await freshStateModule()
  setSessionState('readonly')
  installGlobals({
    fetchImpl: async (url) =>
      url === '/api/status'
        ? makeJSONResponse(200, baseSnapshot())
        : makeJSONResponse(404, { code: 'not_found', message: '接口不存在' }),
  })

  await m.refreshStats()
  assert.equal(m.uiState.stats, null)
  assert.match(m.uiState.statsError, /接口不存在/)

  installGlobals({
    fetchImpl: async (url) =>
      url === '/api/stats'
        ? makeJSONResponse(200, {
            total: 3,
            succeeded: 2,
            failed: 1,
            totalFiles: 9,
            avgTotalMs: 120,
            timing: { pulling: 0.5, verifying: 0.1, applying: 0.3, journal: 0.1 },
          })
        : makeJSONResponse(200, baseSnapshot()),
  })
  await m.refreshStats()
  assert.equal(m.uiState.stats.total, 3)
  assert.equal(m.uiState.statsError, '')
})
