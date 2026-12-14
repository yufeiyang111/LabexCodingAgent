// 本地账号前端契约与安全隔离（批次二）。

import assert from 'node:assert/strict'
import test from 'node:test'
import { readFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { installGlobals, makeJSONResponse } from './test_helpers.mjs'
import { setSessionState, uiSession } from './composables/useSession.js'

const srcRoot = path.dirname(fileURLToPath(import.meta.url))
const read = (rel) => readFile(path.join(srcRoot, rel), 'utf8')

let seq = 0
const freshAccount = () => import(`./composables/useAccount.js?acc=${++seq}`)

test('loadAccountState 读取脱敏账号状态，缺少 settings 权限不发请求，401 撤销本机会话', async () => {
  const m = await freshAccount()
  setSessionState('ready', ['sync'])
  const { fetchCalls } = installGlobals({
    fetchImpl: async () => makeJSONResponse(200, { loggedIn: false }),
  })
  assert.equal(await m.loadAccountState(), false)
  assert.equal(fetchCalls.length, 0)

  setSessionState('ready', ['settings'])
  installGlobals({
    fetchImpl: async () =>
      makeJSONResponse(200, {
        loggedIn: true,
        userId: 12,
        username: 'alice',
        displayName: 'Alice',
        serverUrl: 'https://labex.example.com',
      }),
  })
  assert.equal(await m.loadAccountState(), true)
  assert.equal(m.uiAccount.loggedIn, true)
  assert.equal(m.uiAccount.username, 'alice')
  assert.equal('token' in m.uiAccount, false)

  installGlobals({
    fetchImpl: async () => makeJSONResponse(401, { code: 'session_revoked', message: 'revoked' }),
  })
  assert.equal(await m.loadAccountState(), false)
  assert.equal(uiSession.mode, 'revoked')
})

test('登录遇 422 自动拉取同源图形验证码且不撤销本机会话，密码错 400 同理隔离', async () => {
  const m = await freshAccount()
  setSessionState('ready', ['settings'])

  let changeCount = 0
  const stop = m.onAccountChange(() => {
    changeCount += 1
  })

  const seen = []
  installGlobals({
    fetchImpl: async (url, init = {}) => {
      seen.push({ url, method: init.method || 'GET', body: init.body ? JSON.parse(init.body) : null })
      if (url === '/api/account/login') {
        const body = JSON.parse(init.body)
        if (body.password === 'wrong') {
          return makeJSONResponse(400, { code: 'account_invalid_credentials', message: '用户名或密码错误' })
        }
        if (!body.captchaCode) {
          return makeJSONResponse(422, { code: 'account_captcha_required', message: '请输入图形验证码' })
        }
        return makeJSONResponse(200, {
          loggedIn: true,
          userId: 9,
          username: body.username,
          displayName: '同学',
          serverUrl: body.serverUrl,
        })
      }
      if (url.startsWith('/api/account/captcha')) {
        return makeJSONResponse(200, {
          captchaId: 'cap-77',
          imageUrl: '/api/account/captcha/image?id=cap-77',
          expiresInSeconds: 120,
        })
      }
      if (url === '/api/account/logout') {
        return makeJSONResponse(200, { loggedIn: false })
      }
      return makeJSONResponse(404, {})
    },
  })

  // 1. 密码错（400）：不撤销本机 UI 会话
  assert.equal(await m.loginAccount({ serverUrl: 'https://labex.example.com', username: 'a', password: 'wrong' }), false)
  assert.equal(uiSession.mode, 'ready')
  assert.match(m.uiAccount.feedback.message, /用户名或密码错误/)

  // 2. 触发 422：自动拉取同源验证码图片，不撤销本机会话
  assert.equal(await m.loginAccount({ serverUrl: 'https://labex.example.com', username: 'a', password: 'ok' }), false)
  assert.equal(uiSession.mode, 'ready')
  assert.equal(m.uiAccount.captcha.captchaId, 'cap-77')
  assert.equal(m.uiAccount.captcha.imageUrl, '/api/account/captcha/image?id=cap-77')

  // 3. 带验证码登录成功 + 登出清空
  assert.equal(
    await m.loginAccount({
      serverUrl: 'https://labex.example.com',
      username: 'a',
      password: 'ok',
      captchaId: 'cap-77',
      captchaCode: 'XY12',
    }),
    true,
  )
  assert.equal(m.uiAccount.loggedIn, true)
  assert.equal(m.uiAccount.captcha, null)
  assert.equal(changeCount, 1)

  assert.equal(await m.logoutAccount(), true)
  assert.equal(m.uiAccount.loggedIn, false)
  assert.equal(changeCount, 2)
  stop()
})

test('registerAccount 注册后进入已登录状态', async () => {
  const m = await freshAccount()
  setSessionState('ready', ['settings'])
  installGlobals({
    fetchImpl: async (url, init = {}) => {
      assert.equal(url, '/api/account/register')
      const body = JSON.parse(init.body)
      return makeJSONResponse(200, {
        loggedIn: true,
        userId: 33,
        username: body.username,
        displayName: body.displayName || '',
        serverUrl: body.serverUrl,
      })
    },
  })
  assert.equal(
    await m.registerAccount({
      serverUrl: 'https://labex.example.com',
      username: 'bob',
      password: 'password123',
      displayName: 'Bob',
    }),
    true,
  )
  assert.equal(m.uiAccount.loggedIn, true)
  assert.equal(m.uiAccount.userId, 33)
})

test('源码断言：左下角账户入口、模态框、Web 风格表单与设置页，均无直连 fetch 或 token 持久化', async () => {
  const panel = await read('components/AccountPanel.vue')
  const authForm = await read('components/AccountAuthForm.vue')
  const modal = await read('components/AccountModal.vue')
  const settings = await read('views/SettingsView.vue')
  const dashboard = await read('views/DashboardView.vue')
  const app = await read('App.vue')

  assert.match(panel, /<AppIcon name="user" \/>/)
  assert.match(panel, /已登录 · \{\{ uiAccount\.username \}\}/)
  assert.match(panel, /退出登录/)
  assert.match(panel, /<AccountAuthForm\b/)
  assert.equal(/localStorage|fetch\(/.test(panel), false, 'AccountPanel 不直连也不自行持久化账号状态')

  assert.match(authForm, /uiAccount\.captcha\.imageUrl/)
  assert.match(authForm, /两次输入的密码不一致/)
  assert.match(authForm, /showServerField/)
  assert.match(authForm, /BrandMark/)
  assert.match(authForm, /OAuthProviderIcon/)
  assert.match(authForm, /auth-seg-tabs/)
  assert.match(authForm, /auth-input-eye/)
  assert.match(authForm, /inviteCode/)
  assert.match(authForm, /startOAuthLogin/)
  assert.equal(/localStorage|fetch\(/.test(authForm), false, 'AccountAuthForm 不直连也不自行持久化')

  assert.match(modal, /auth-dialog/)
  assert.match(modal, /BrandMark/)
  assert.match(modal, /AccountAuthForm/)
  assert.match(modal, /设置本地头像/)
  assert.equal(/localStorage|fetch\(/.test(modal), false, 'AccountModal 不直连也不自行持久化')

  const oauthIcon = await read('components/icons/OAuthProviderIcon.vue')
  assert.match(oauthIcon, /github/)
  assert.match(oauthIcon, /google/)
  assert.equal(/localStorage|fetch\(|https?:/.test(oauthIcon), false, '第三方图标内联 SVG 且无外链')

  assert.match(settings, /<AccountPanel\b/)
  assert.match(dashboard, /showAccountGuide/)
  assert.match(dashboard, /pairing-guide/)
  assert.equal(/fetch\(/.test(dashboard), false, '看板不得直接发请求')
  assert.match(app, /loadAccountState\(\)/)
  assert.match(app, /vsc-activity-account/)
  assert.match(app, /<AccountModal\s*\/>/)
})

test('本地头像与账户模态框：仅走同源 /api/account/avatar（不用 data:），支持设置与清除', async () => {
  const m = await freshAccount()
  setSessionState('ready', ['settings'])
  const reqs = []
  installGlobals({
    fetchImpl: async (url, init = {}) => {
      reqs.push({ url, method: init.method || 'GET', body: init.body })
      if (url === '/api/account/state') {
        return makeJSONResponse(200, {
          loggedIn: true,
          userId: 9,
          username: 'carol',
          hasAvatar: true,
          avatarVersion: 3,
          defaultServerUrl: 'https://labexagent.123845.xyz',
        })
      }
      if (url === '/api/account/avatar') {
        return makeJSONResponse(200, { hasAvatar: true, avatarVersion: 8 })
      }
      if (url === '/api/account/avatar/clear') {
        return makeJSONResponse(200, { hasAvatar: false, avatarVersion: 0 })
      }
      return makeJSONResponse(404, {})
    },
  })

  await m.loadAccountState()
  assert.equal(m.uiAccount.defaultServerUrl, 'https://labexagent.123845.xyz')
  assert.equal(m.accountAvatarUrl.value, '/api/account/avatar?v=3')
  assert.equal(m.accountAvatarUrl.value.startsWith('data:'), false)
  assert.equal(m.accountInitial.value, 'C')

  // 不允许超限或非图片
  assert.equal(await m.uploadAccountAvatar({ size: m.AVATAR_MAX_BYTES + 1, type: 'image/png', name: 'big.png' }), false)
  assert.equal(await m.uploadAccountAvatar({ size: 100, type: 'text/plain', name: 'note.txt' }), false)
  assert.equal(reqs.filter((r) => r.url === '/api/account/avatar').length, 0)

  // 上传合法 PNG
  assert.equal(await m.uploadAccountAvatar({ size: 128, type: 'image/png', name: 'me.png' }), true)
  assert.equal(m.accountAvatarUrl.value, '/api/account/avatar?v=8')
  assert.equal(m.accountAvatarUrl.value.startsWith('data:'), false)

  // 清除恢复默认
  assert.equal(await m.clearAccountAvatar(), true)
  assert.equal(m.uiAccount.hasAvatar, false)
  assert.equal(m.accountAvatarUrl.value, '')

  m.openAccountModal('register')
  assert.equal(m.uiAccount.modalOpen, true)
  assert.equal(m.uiAccount.modalMode, 'register')
  m.closeAccountModal()
  assert.equal(m.uiAccount.modalOpen, false)
})

test('useAccountOAuth：拉取认证能力配置、发起第三方登录轮询完成与主动取消', async () => {
  const oauth = await import('./composables/useAccountOAuth.js')
  const account = await import('./composables/useAccount.js')
  setSessionState('ready', ['settings'])

  let pollStatus = 'pending'
  let successCalled = 0
  const queuedTimers = []
  const origSetTimeout = globalThis.setTimeout
  const origClearTimeout = globalThis.clearTimeout

  try {
    installGlobals({
      fetchImpl: async (url) => {
        if (url.startsWith('/api/account/config')) {
          return makeJSONResponse(200, {
            inviteCodeEnabled: true,
            oauthProviders: ['github', 'google'],
            desktopOAuthSupported: true,
            resolvedServerUrl: 'https://labex.example.com',
          })
        }
        if (url === '/api/account/oauth/start') {
          return makeJSONResponse(200, { attemptId: 'att-1', provider: 'github', status: 'pending' })
        }
        if (url.startsWith('/api/account/oauth/status')) {
          if (pollStatus === 'succeeded') {
            return makeJSONResponse(200, {
              attemptId: 'att-1',
              status: 'succeeded',
              account: { loggedIn: true, userId: 77, username: 'gh_dev', displayName: 'GH Dev' },
            })
          }
          return makeJSONResponse(200, { attemptId: 'att-1', status: 'pending' })
        }
        if (url === '/api/account/oauth/cancel') {
          return makeJSONResponse(200, { cancelled: true })
        }
        return makeJSONResponse(404, {})
      },
    })
    globalThis.setTimeout = (fn) => {
      queuedTimers.push(fn)
      return queuedTimers.length
    }
    globalThis.clearTimeout = () => {}

    assert.equal(await oauth.loadAuthConfig(), true)
    assert.equal(oauth.uiAuthConfig.inviteCodeEnabled, true)
    assert.deepEqual(oauth.uiAuthConfig.oauthProviders, ['github', 'google'])
    assert.equal(oauth.uiAuthConfig.desktopOAuthSupported, true)

    assert.equal(
      await oauth.startOAuthLogin('github', '', {
        onSuccess: () => {
          successCalled++
        },
      }),
      true,
    )
    assert.equal(oauth.uiOAuthFlow.pending, true)
    assert.equal(queuedTimers.length, 1)

    // 第 1 次轮询仍 pending，然后置为 succeeded 后触发下一次轮询完成登录
    await queuedTimers.shift()()
    assert.equal(oauth.uiOAuthFlow.pending, true)
    pollStatus = 'succeeded'
    await queuedTimers.shift()()
    assert.equal(oauth.uiOAuthFlow.pending, false)
    assert.equal(successCalled, 1)
    assert.equal(account.uiAccount.loggedIn, true)
    assert.equal(account.uiAccount.username, 'gh_dev')

    // 取消分支
    assert.equal(await oauth.startOAuthLogin('google'), true)
    assert.equal(oauth.uiOAuthFlow.pending, true)
    await oauth.cancelOAuthLogin()
    assert.equal(oauth.uiOAuthFlow.pending, false)
    assert.match(account.uiAccount.feedback.message, /已取消/)
  } finally {
    oauth.resetOAuthState()
    globalThis.setTimeout = origSetTimeout
    globalThis.clearTimeout = origClearTimeout
  }
})
