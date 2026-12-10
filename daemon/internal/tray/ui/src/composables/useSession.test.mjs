// 会话与安全约束测试。
//
// 迁移到 Vue 后，原 app.js 的安全断言落在 useSession 上：
// bootstrap 一次性兑换、token 即时清空、Origin 精确校验。这些不是实现细节，
// 是这个页面的正确性基础。

import assert from 'node:assert/strict'
import test from 'node:test'
import { createDeferred, makeJSONResponse, baseSnapshot } from '../test_helpers.mjs'

async function freshModule() {
  return import(`./useSession.js?fresh=${Math.random()}`)
}

function installGlobals({ origin = 'http://127.0.0.1:43210', bootstrap, fetchImpl } = {}) {
  const fetchCalls = []
  const sandbox = {
    location: { origin, href: origin + '/', hash: '' },
    document: {
      documentElement: { attributes: {}, setAttribute(k, v) { this.attributes[k] = v }, removeAttribute(k) { delete this.attributes[k] } },
      hidden: false,
      addEventListener() {},
      removeEventListener() {},
      get cookie() { throw new Error('页面不得读取 document.cookie') },
      set cookie(_v) { throw new Error('页面不得写入 document.cookie') },
    },
    localStorage: {
      data: new Map(),
      getItem(k) { return this.data.has(k) ? this.data.get(k) : null },
      setItem(k, v) { this.data.set(k, String(v)) },
      removeItem(k) { this.data.delete(k) },
    },
    matchMedia: () => ({ matches: false }),
    setInterval: () => 1,
    clearInterval: () => {},
    setTimeout: () => 1,
    clearTimeout: () => {},
    fetch: async (url, init = {}) => {
      fetchCalls.push({ url: String(url), init })
      return fetchImpl(String(url), init)
    },
  }
  sandbox.window = sandbox
  sandbox.globalThis = sandbox
  if (bootstrap !== undefined) sandbox.__LABEX_UI_BOOTSTRAP__ = bootstrap

  globalThis.location = sandbox.location
  globalThis.window = sandbox
  globalThis.document = sandbox.document
  globalThis.localStorage = sandbox.localStorage
  globalThis.matchMedia = sandbox.matchMedia
  globalThis.setInterval = sandbox.setInterval
  globalThis.clearInterval = sandbox.clearInterval
  globalThis.setTimeout = sandbox.setTimeout
  globalThis.clearTimeout = sandbox.clearTimeout
  globalThis.fetch = sandbox.fetch

  return { fetchCalls, sandbox }
}

const flush = async (rounds = 10) => {
  for (let i = 0; i < rounds; i++) await Promise.resolve()
}

test('无 bootstrap 时保持只读，不请求 /api/session', async () => {
  const m = await freshModule()
  const { fetchCalls } = installGlobals({ fetchImpl: async () => makeJSONResponse(200, baseSnapshot()) })
  m.consumeBootstrapOnce()
  await flush()

  assert.equal(m.uiSession.mode, 'readonly')
  assert.ok(!fetchCalls.some((c) => c.url === '/api/session'), '不应请求会话接口')
  assert.equal(m.hasCap('sync'), false)
})

test('Origin 不匹配时丢弃 bootstrap 并保持只读', async () => {
  const m = await freshModule()
  const { fetchCalls } = installGlobals({
    origin: 'http://127.0.0.1:43210',
    bootstrap: { origin: 'http://127.0.0.1:9999', token: 'abc123' },
    fetchImpl: async () => makeJSONResponse(200, baseSnapshot()),
  })
  m.consumeBootstrapOnce()
  await flush()

  assert.equal(m.uiSession.mode, 'rejected')
  assert.ok(!fetchCalls.some((c) => c.url === '/api/session'), '来源不匹配时不得发起兑换')
})

test('localhost 别名不是精确 loopback origin', async () => {
  const m = await freshModule()
  const { fetchCalls } = installGlobals({
    origin: 'http://localhost:43210',
    bootstrap: { origin: 'http://localhost:43210', token: 'abc123' },
    fetchImpl: async () => makeJSONResponse(200, baseSnapshot()),
  })
  m.consumeBootstrapOnce()
  await flush()

  assert.equal(m.uiSession.mode, 'rejected')
  assert.ok(!fetchCalls.some((c) => c.url === '/api/session'))
})

test('token 含空白字符时被拒绝', async () => {
  const m = await freshModule()
  const { fetchCalls } = installGlobals({
    bootstrap: { origin: 'http://127.0.0.1:43210', token: 'abc 123' },
    fetchImpl: async () => makeJSONResponse(200, baseSnapshot()),
  })
  m.consumeBootstrapOnce()
  await flush()

  assert.equal(m.uiSession.mode, 'rejected')
  assert.ok(!fetchCalls.some((c) => c.url === '/api/session'))
})

test('空 token 被拒绝', async () => {
  const m = await freshModule()
  const { fetchCalls } = installGlobals({
    bootstrap: { origin: 'http://127.0.0.1:43210', token: '' },
    fetchImpl: async () => makeJSONResponse(200, baseSnapshot()),
  })
  m.consumeBootstrapOnce()
  await flush()

  assert.equal(m.uiSession.mode, 'rejected')
  assert.ok(!fetchCalls.some((c) => c.url === '/api/session'))
})

test('一次性 bootstrap 只兑换一次，且全局引用立即清除', async () => {
  const m = await freshModule()
  const { fetchCalls, sandbox } = installGlobals({
    bootstrap: { origin: 'http://127.0.0.1:43210', token: 'secret-token' },
    fetchImpl: async (url) => {
      if (url === '/api/session') {
        return makeJSONResponse(200, { authenticated: true, capabilities: ['sync'] })
      }
      return makeJSONResponse(200, baseSnapshot())
    },
  })
  m.consumeBootstrapOnce()
  await flush()

  const sessionCalls = fetchCalls.filter((c) => c.url === '/api/session')
  assert.equal(sessionCalls.length, 1, '只能兑换一次')
  assert.equal(m.uiSession.mode, 'ready')
  assert.deepEqual(m.uiSession.capabilities, ['sync'])
  assert.equal(sandbox.__LABEX_UI_BOOTSTRAP__, undefined, '全局 bootstrap 引用必须被清除')
})

test('重复调用 consumeBootstrapOnce 不会二次兑换', async () => {
  const m = await freshModule()
  const { fetchCalls } = installGlobals({
    bootstrap: { origin: 'http://127.0.0.1:43210', token: 'abc' },
    fetchImpl: async (url) => {
      if (url === '/api/session') {
        return makeJSONResponse(200, { authenticated: true, capabilities: ['sync'] })
      }
      return makeJSONResponse(200, baseSnapshot())
    },
  })
  m.consumeBootstrapOnce()
  await flush()
  m.consumeBootstrapOnce()
  await flush()

  assert.equal(fetchCalls.filter((c) => c.url === '/api/session').length, 1)
})

test('bootstrap 慢响应挂起期间会话保持 exchanging，动作不可用', async () => {
  const m = await freshModule()
  const deferred = createDeferred()
  installGlobals({
    bootstrap: { origin: 'http://127.0.0.1:43210', token: 'abc' },
    fetchImpl: async (url) => {
      if (url === '/api/session') return deferred.promise
      return makeJSONResponse(200, baseSnapshot())
    },
  })
  m.consumeBootstrapOnce()
  await flush()

  assert.equal(m.uiSession.mode, 'exchanging')
  assert.equal(m.hasCap('sync'), false)

  deferred.resolve(makeJSONResponse(200, { authenticated: true, capabilities: ['sync'] }))
  await flush()
  assert.equal(m.uiSession.mode, 'ready')
})

test('兑换失败时保持只读并给出可读原因', async () => {
  const m = await freshModule()
  installGlobals({
    bootstrap: { origin: 'http://127.0.0.1:43210', token: 'abc' },
    fetchImpl: async () => makeJSONResponse(401, { code: 'unauthorized', message: '已使用' }),
  })
  m.consumeBootstrapOnce()
  await flush()

  assert.equal(m.uiSession.mode, 'failed')
  assert.equal(m.hasCap('sync'), false)
  assert.ok(m.sessionUnavailableReason('sync').length > 0)
})

test('authenticated 不为 true 时不授予 capability', async () => {
  const m = await freshModule()
  installGlobals({
    bootstrap: { origin: 'http://127.0.0.1:43210', token: 'abc' },
    fetchImpl: async () => makeJSONResponse(200, { authenticated: false, capabilities: ['sync'] }),
  })
  m.consumeBootstrapOnce()
  await flush()

  assert.equal(m.uiSession.mode, 'failed')
  assert.equal(m.hasCap('sync'), false)
})

test('503 service_stopping 触发退出回调而不建立会话', async () => {
  const m = await freshModule()
  let stopped = false
  installGlobals({
    bootstrap: { origin: 'http://127.0.0.1:43210', token: 'abc' },
    fetchImpl: async () => makeJSONResponse(503, { code: 'service_stopping', message: 'stopping' }),
  })
  m.consumeBootstrapOnce({ onServiceStopping: () => { stopped = true } })
  await flush()

  assert.equal(stopped, true)
  assert.equal(m.hasCap('sync'), false)
})

test('权限不足时给出缺少的具体 capability', async () => {
  const m = await freshModule()
  installGlobals({
    bootstrap: { origin: 'http://127.0.0.1:43210', token: 'abc' },
    fetchImpl: async () => makeJSONResponse(200, { authenticated: true, capabilities: ['sync'] }),
  })
  m.consumeBootstrapOnce()
  await flush()

  assert.equal(m.hasCap('sync'), true)
  assert.equal(m.hasCap('shutdown'), false)
  assert.ok(m.sessionUnavailableReason('shutdown').includes('shutdown'))
})

test('bootstrap 慢响应挂起期间已清除全局引用与注入字段，且只兑换一次', async () => {
  const m = await freshModule()
  const deferred = createDeferred()
  const injected = { origin: 'http://127.0.0.1:43210', token: 'slow-secret-token' }
  let sessionPosts = 0
  const { sandbox } = installGlobals({
    bootstrap: injected,
    fetchImpl: async (url) => {
      if (url === '/api/session') {
        sessionPosts += 1
        return deferred.promise
      }
      return makeJSONResponse(200, baseSnapshot())
    },
  })
  m.consumeBootstrapOnce()
  await flush()

  assert.equal(sessionPosts, 1)
  assert.equal('__LABEX_UI_BOOTSTRAP__' in sandbox, false, '全局引用必须立即清除')
  assert.equal(injected.token, '', '注入对象的 token 字段必须立即清空')
  assert.equal(m.uiSession.mode, 'exchanging')
  assert.equal(m.hasCap('sync'), false)

  deferred.resolve(makeJSONResponse(200, { authenticated: true, capabilities: ['sync'] }))
  await flush()
  assert.equal(sessionPosts, 1, '挂起期间不得重复兑换')
  assert.equal(m.uiSession.mode, 'ready')
})

test('兑换请求形状固定：POST + same-origin + JSON，且只带 bootstrap 字段', async () => {
  const m = await freshModule()
  const { fetchCalls } = installGlobals({
    bootstrap: { origin: 'http://127.0.0.1:43210', token: 'shape-token' },
    fetchImpl: async (url) =>
      url === '/api/session'
        ? makeJSONResponse(200, { authenticated: true, capabilities: ['sync'] })
        : makeJSONResponse(200, baseSnapshot()),
  })
  m.consumeBootstrapOnce()
  await flush()

  const call = fetchCalls.find((c) => c.url === '/api/session')
  assert.equal(call.init.method, 'POST')
  assert.equal(call.init.credentials, 'same-origin')
  assert.equal(call.init.headers['Content-Type'], 'application/json')
  assert.deepEqual(JSON.parse(call.init.body), { bootstrap: 'shape-token' })
})

test('兑换完成后会话状态与不可用原因都不含 token', async () => {
  const m = await freshModule()
  installGlobals({
    bootstrap: { origin: 'http://127.0.0.1:43210', token: 'leak-check-token' },
    fetchImpl: async (url) =>
      url === '/api/session'
        ? makeJSONResponse(200, { authenticated: true, capabilities: ['sync'] })
        : makeJSONResponse(200, baseSnapshot()),
  })
  m.consumeBootstrapOnce()
  await flush()

  assert.equal(JSON.stringify(m.uiSession).includes('leak-check-token'), false)
  assert.equal(m.sessionUnavailableReason('shutdown').includes('leak-check-token'), false)
})
