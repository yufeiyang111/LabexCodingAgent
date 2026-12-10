// 设置页状态层契约测试。
//
// 配对码必须原样交给后端（规范化在 PairingClient.Pair 里）；动作需要 pair / settings 权限；
// 401 一律撤销会话且不重试兑换；清理与解除配对都必须先确认。

import assert from 'node:assert/strict'
import test from 'node:test'
import {
  baseSnapshot,
  flushMicrotasks,
  installGlobals,
  makeJSONResponse,
} from '../test_helpers.mjs'
import { setSessionState, uiSession } from './useSession.js'

let seq = 0
const freshModule = () => import(`./useSettings.js?fresh=${++seq}`)

const flush = () => flushMicrotasks()

const usage = {
  totalBytes: 940,
  totalFiles: 7,
  journal: { bytes: 140, files: 2 },
  stats: { bytes: 230, files: 2 },
  uiProfile: { bytes: 500, files: 1 },
  locks: { bytes: 10, files: 1 },
}

const settingsPayload = (overrides = {}) => ({
  stateDir: 'C:\\Users\\alice\\AppData\\Local\\LabexAgent',
  autoStart: false,
  autoStartSupported: true,
  stateDirSupported: true,
  usage,
  ...overrides,
})

function installRouter(handlers) {
  const calls = []
  return installGlobals({
    fetchImpl: async (url, init = {}) => {
      calls.push({ url, init, body: init.body })
      const handler = handlers[url]
      if (!handler) return makeJSONResponse(404, { code: 'not_found', message: '接口不存在' })
      return handler(init)
    },
  })
}

test('配对码原样透传，UI 不做规范化', async () => {
  const m = await freshModule()
  setSessionState('ready', ['pair', 'settings'])
  let seen = null
  const { fetchCalls } = installRouter({
    '/api/pair': (init) => {
      seen = JSON.parse(init.body)
      return makeJSONResponse(200, { paired: true, deviceId: 'dev-1' })
    },
    '/api/status': () => makeJSONResponse(200, baseSnapshot()),
  })

  await m.pairDevice('https://labex.example.com', 'abcd-1234')
  await flush()

  assert.deepEqual(seen, { serverUrl: 'https://labex.example.com', code: 'abcd-1234' })
  const pairCalls = fetchCalls.filter((c) => c.url === '/api/pair')
  assert.equal(pairCalls.length, 1)
  assert.equal(pairCalls[0].init.method, 'POST')
  assert.equal(pairCalls[0].init.headers['Content-Type'], 'application/json')
  assert.equal(m.uiSettings.pairFeedback.kind, 'info')
  assert.ok(
    fetchCalls.some((c) => c.url === '/api/status'),
    '配对成功后必须刷新状态视图',
  )
})

test('配对被拒时如实展示服务端原因且不重试', async () => {
  const m = await freshModule()
  setSessionState('ready', ['pair', 'settings'])
  const { fetchCalls } = installRouter({
    '/api/pair': () => makeJSONResponse(400, { code: 'pair_rejected', message: '配对码无效或已使用' }),
  })

  await m.pairDevice('https://labex.example.com', 'ABCD-1234')
  await flush()

  assert.equal(m.uiSettings.pairFeedback.kind, 'danger')
  assert.match(m.uiSettings.pairFeedback.message, /配对码无效或已使用/)
  assert.equal(fetchCalls.filter((c) => c.url === '/api/pair').length, 1)
})

test('缺少 pair 权限时不发请求', async () => {
  const m = await freshModule()
  setSessionState('ready', ['settings'])
  const { fetchCalls } = installRouter({})

  await m.pairDevice('https://labex.example.com', 'ABCD-1234')
  m.openUnpairConfirm()
  await m.unpairDevice()
  await flush()

  assert.equal(fetchCalls.length, 0)
  assert.equal(m.uiSettings.unpairConfirmOpen, false)
})

test('401 后撤销会话且不重试兑换 bootstrap', async () => {
  const m = await freshModule()
  setSessionState('ready', ['pair', 'settings'])
  const { fetchCalls } = installRouter({
    '/api/pair': () => makeJSONResponse(401, { code: 'session_revoked', message: 'session revoked' }),
  })

  await m.pairDevice('https://labex.example.com', 'ABCD-1234')
  await flush()

  assert.equal(uiSession.mode, 'revoked')
  assert.equal(m.uiSettings.pairFeedback.kind, 'danger')
  assert.match(m.uiSettings.pairFeedback.message, /重新打开/)
  assert.equal(fetchCalls.filter((c) => c.url === '/api/session').length, 0)
})

test('解除配对必须先确认', async () => {
  const m = await freshModule()
  setSessionState('ready', ['pair', 'settings'])
  let unpairPosts = 0
  const { fetchCalls } = installRouter({
    '/api/unpair': () => {
      unpairPosts += 1
      return makeJSONResponse(200, { paired: false })
    },
    '/api/status': () => makeJSONResponse(200, baseSnapshot({ paired: false, pairedKnown: true })),
  })

  m.openUnpairConfirm()
  assert.equal(m.uiSettings.unpairConfirmOpen, true)
  assert.equal(unpairPosts, 0, '未确认不得调用接口')

  m.cancelUnpairConfirm()
  assert.equal(m.uiSettings.unpairConfirmOpen, false)
  assert.equal(unpairPosts, 0)

  m.openUnpairConfirm()
  await m.unpairDevice()
  await flush()

  assert.equal(unpairPosts, 1)
  assert.equal(m.uiSettings.unpairConfirmOpen, false)
  assert.ok(fetchCalls.some((c) => c.url === '/api/status'))
})

test('读取设置：成功时落地，失败时如实标记且不伪造', async () => {
  const m = await freshModule()
  setSessionState('ready', ['pair', 'settings'])
  installRouter({ '/api/settings': () => makeJSONResponse(200, settingsPayload()) })

  await m.loadSettings()
  assert.equal(m.uiSettings.settings.stateDir, settingsPayload().stateDir)
  assert.equal(m.uiSettings.error, '')

  const failing = await freshModule()
  installRouter({
    '/api/settings': () => makeJSONResponse(503, { code: 'settings_unavailable', message: '设置暂不可用' }),
  })
  await failing.loadSettings()
  assert.equal(failing.uiSettings.settings, null)
  assert.match(failing.uiSettings.error, /设置暂不可用/)
})

test('写设置：存储位置变更必须提示重启', async () => {
  const m = await freshModule()
  setSessionState('ready', ['pair', 'settings'])
  let settingsPosts = 0
  installRouter({
    '/api/settings': (init) => {
      if (init.method === 'POST') {
        settingsPosts += 1
        assert.deepEqual(JSON.parse(init.body), { stateDir: 'D:\\data\\labex' })
        return makeJSONResponse(200, { autoStart: false, stateDir: 'C:\\old', pendingStateDir: 'D:\\data\\labex', restartRequired: true })
      }
      return makeJSONResponse(200, settingsPayload())
    },
  })

  await m.updateSettings({ stateDir: 'D:\\data\\labex' })
  await flush()

  assert.equal(settingsPosts, 1)
  assert.match(m.uiSettings.settingsFeedback.message, /重启/)
})

test('缺少 settings 权限时不发请求', async () => {
  const m = await freshModule()
  setSessionState('ready', ['pair'])
  const { fetchCalls } = installRouter({})

  await m.updateSettings({ autoStart: true })
  m.openCleanConfirm('statsAll')
  await m.confirmClean()
  await flush()

  assert.equal(fetchCalls.length, 0)
  assert.equal(m.uiSettings.cleanConfirmKey, '')
})

test('清理必须先确认，成功后用返回的占用刷新', async () => {
  const m = await freshModule()
  setSessionState('ready', ['pair', 'settings'])
  let cleanPosts = 0
  installRouter({
    '/api/settings': () => makeJSONResponse(200, settingsPayload()),
    '/api/storage/clean': (init) => {
      cleanPosts += 1
      assert.deepEqual(JSON.parse(init.body), { target: 'stats', scope: 'all' })
      return makeJSONResponse(200, {
        target: 'stats',
        scope: 'all',
        removedRows: 3,
        usage: { ...usage, stats: { bytes: 0, files: 0 }, totalBytes: 710 },
      })
    },
  })

  await m.loadSettings()
  m.openCleanConfirm('statsAll')
  assert.equal(m.uiSettings.cleanConfirmKey, 'statsAll')
  assert.equal(cleanPosts, 0, '未确认不得调用接口')

  m.cancelCleanConfirm()
  assert.equal(m.uiSettings.cleanConfirmKey, '')
  assert.equal(cleanPosts, 0)

  m.openCleanConfirm('statsAll')
  await m.confirmClean()
  await flush()

  assert.equal(cleanPosts, 1)
  assert.equal(m.uiSettings.cleanConfirmKey, '')
  assert.equal(m.uiSettings.settings.usage.stats.bytes, 0)
  assert.equal(m.uiSettings.settings.usage.totalBytes, 710)
})

test('清理 UI 缓存被占用时如实展示 409', async () => {
  const m = await freshModule()
  setSessionState('ready', ['pair', 'settings'])
  installRouter({
    '/api/storage/clean': () =>
      makeJSONResponse(409, { code: 'ui_cache_busy', message: '请先关闭所有窗口后重试' }),
  })

  m.openCleanConfirm('uiCache')
  await m.confirmClean()
  await flush()

  assert.equal(m.uiSettings.cleanFeedback.kind, 'danger')
  assert.match(m.uiSettings.cleanFeedback.message, /关闭所有窗口/)
})

test('界面不提供 journal 清理入口', async () => {
  const m = await freshModule()
  setSessionState('ready', ['pair', 'settings'])
  const { fetchCalls } = installRouter({})

  assert.equal(
    Object.values(m.CLEAN_TARGETS).some((spec) => spec.target === 'journal'),
    false,
    'journal 是回滚依据，界面不得提供删除',
  )

  m.openCleanConfirm('journal')
  await m.confirmClean()
  await flush()

  assert.equal(m.uiSettings.cleanConfirmKey, '')
  assert.equal(fetchCalls.length, 0)
})
