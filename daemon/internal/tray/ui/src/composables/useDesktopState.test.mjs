// 状态读取与可见性契约测试。
//
// 迁移自原 app_status.test.mjs：状态刷新防重入、慢返回的旧响应不覆盖较新响应、
// 503 service_stopping 进入退出态、状态服务不可达时如实标记、Windows 不显示退出后台、
// 凭据状态未知不得误显示未配对、不写多余持久存储。
// 这些是安全与正确性约束，不是实现细节。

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
import { setSessionState } from './useSession.js'

const flush = () => flushMicrotasks()

const statusOnly = (snap) => async (url) => {
  if (url === '/api/status') return makeJSONResponse(200, snap)
  return makeJSONResponse(404, { code: 'not_found', message: '接口不存在' })
}

test('状态刷新防重入：手动刷新挂起时自动轮询与重复点击都被拒', async () => {
  const m = await freshStateModule()
  setSessionState('readonly')
  let statusCalls = 0
  const def = createDeferred()
  installGlobals({
    fetchImpl: async (url) => {
      if (url !== '/api/status') return makeJSONResponse(404, { code: 'not_found', message: 'x' })
      statusCalls += 1
      return def.promise
    },
  })

  const manual = m.refreshStatus({ manual: true })
  assert.equal(statusCalls, 1)

  await m.refreshStatus({ manual: false })
  assert.equal(statusCalls, 1, '手动刷新挂起期间自动轮询必须被拒')

  const secondManual = m.refreshStatus({ manual: true })
  assert.equal(statusCalls, 1, '手动刷新挂起期间重复点击必须被拒')

  def.resolve(makeJSONResponse(200, baseSnapshot()))
  await manual
  await secondManual
  assert.equal(m.uiState.snapshot.connectionState, 'connected')
  assert.equal(m.uiState.manualRefreshPending, false)
})

test('慢返回的旧响应绝不覆盖较新响应', async () => {
  const m = await freshStateModule()
  setSessionState('readonly')
  const older = createDeferred()
  const newer = createDeferred()
  let statusCalls = 0
  installGlobals({
    fetchImpl: async (url) => {
      if (url !== '/api/status') return makeJSONResponse(404, { code: 'not_found', message: 'x' })
      statusCalls += 1
      return statusCalls === 1 ? older.promise : newer.promise
    },
  })

  const autoPoll = m.refreshStatus({ manual: false })
  const manual = m.refreshStatus({ manual: true })
  assert.equal(statusCalls, 2)

  newer.resolve(
    makeJSONResponse(
      200,
      baseSnapshot({
        connectionState: 'connected',
        connectionLabel: '在线 · 已连接',
        bindings: [{ projectId: 88, localPath: '/new', cursor: 99 }],
      }),
    ),
  )
  await manual
  assert.equal(m.uiState.snapshot.connectionState, 'connected')
  assert.equal(m.uiState.snapshot.bindings[0].projectId, 88)

  older.resolve(
    makeJSONResponse(
      200,
      baseSnapshot({
        connectionState: 'retry',
        connectionLabel: '离线 · 重连中',
        bindings: [{ projectId: 1, localPath: '/old', cursor: 1 }],
      }),
    ),
  )
  await autoPoll
  await flush()

  assert.equal(m.uiState.snapshot.connectionState, 'connected', '旧响应不得覆盖较新状态')
  assert.equal(m.uiState.snapshot.bindings[0].projectId, 88)
  assert.equal(m.uiState.statusUnreachable, false)
})

test('503 service_stopping 进入退出态，且不再接受新的状态请求', async () => {
  const m = await freshStateModule()
  setSessionState('readonly')
  const { fetchCalls } = installGlobals({
    fetchImpl: async () =>
      makeJSONResponse(503, { code: 'service_stopping', message: 'service is shutting down' }),
  })

  await m.refreshStatus({ manual: false })
  assert.equal(m.uiState.shuttingDown, true)
  assert.match(m.syncDisableReason(m.uiState.snapshot), /退出/)

  const before = fetchCalls.length
  await m.refreshStatus({ manual: true })
  assert.equal(fetchCalls.length, before, '退出态不得再发起状态请求')
})

test('状态服务不可达时如实标记，不伪造已连接', async () => {
  const m = await freshStateModule()
  setSessionState('readonly')
  installGlobals({
    fetchImpl: async () => {
      throw new Error('Failed to fetch')
    },
  })

  await m.refreshStatus({ manual: false })
  assert.equal(m.uiState.statusUnreachable, true)
  assert.equal(m.uiState.snapshot, null, '不可达时不得伪造快照')
  assert.match(m.uiState.unreachableMessage, /无法读取本地状态接口/)
  assert.match(m.syncDisableReason(m.uiState.snapshot), /不可达/)
})

test('不可达不覆盖最后一次真实快照，也不把旧快照当成已连接', async () => {
  const m = await freshStateModule()
  setSessionState('readonly')
  let fail = false
  installGlobals({
    fetchImpl: async () => {
      if (fail) throw new Error('Failed to fetch')
      return makeJSONResponse(
        200,
        baseSnapshot({ connectionState: 'retry', connectionLabel: '离线 · 重连中' }),
      )
    },
  })

  await m.refreshStatus({ manual: false })
  fail = true
  await m.refreshStatus({ manual: false })

  assert.equal(m.uiState.statusUnreachable, true)
  assert.equal(m.uiState.snapshot.connectionState, 'retry')
  assert.match(m.syncDisableReason(m.uiState.snapshot), /不可达/)
})

test('Windows 不显示退出后台区块', async () => {
  const m = await freshStateModule()
  assert.equal(m.showsShutdownSection(baseSnapshot({ os: 'windows', traySupported: true })), false)
  assert.equal(m.showsShutdownSection(baseSnapshot({ os: 'linux', traySupported: false })), true)
  assert.equal(m.showsShutdownSection(null), false)
})

test('凭据状态未知时不得误显示未配对引导', async () => {
  const m = await freshStateModule()

  assert.equal(
    m.isConfirmedUnpaired(
      baseSnapshot({
        paired: false,
        pairedKnown: false,
        deviceId: '',
        connectionState: 'unknown',
        connectionLabel: '状态未知',
      }),
    ),
    false,
    '状态未知不是未配对',
  )
  assert.equal(
    m.isConfirmedUnpaired(
      baseSnapshot({
        paired: false,
        pairedKnown: true,
        deviceId: '',
        connectionState: 'unpaired',
        connectionLabel: '未配对',
      }),
    ),
    true,
  )
  assert.equal(m.isConfirmedUnpaired(baseSnapshot()), false, '已配对不得显示未配对引导')
  assert.equal(m.isConfirmedUnpaired(null), false)
})

test('启动与刷新不写任何浏览器持久存储，只有显式切换主题才写主题键', async () => {
  const m = await freshStateModule()
  setSessionState('readonly')
  const { sandbox } = installGlobals({ fetchImpl: statusOnly(baseSnapshot()) })

  m.initTheme()
  await m.refreshStatus({ manual: false })
  await m.refreshStats()
  assert.equal(sandbox.localStorage.data.size, 0)

  m.toggleTheme()
  assert.deepEqual([...sandbox.localStorage.data.keys()], [m.THEME_KEY])
})
