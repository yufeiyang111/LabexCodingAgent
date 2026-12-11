// 本机 UI 会话：bootstrap 一次性兑换与 capability 判定。
//
// 这里的安全约束不是实现细节，是这个页面的正确性基础：
//   - bootstrap token 一次性兑换，发起请求前就清空内存与全局引用；
//   - Origin 必须与页面 origin 精确相等，localhost 别名不算；
//   - 任何状态视图都不含 token。
// 迁移到 Vue 时这些逻辑整体搬进这里，视图层只消费 capability。

import { reactive, readonly } from 'vue'
import { SESSION_REASONS } from './labels.js'

const session = reactive({ mode: 'readonly', capabilities: [], reason: '' })

export const setSessionState = (mode, caps = [], reason = '') => {
  session.mode = mode
  session.capabilities = caps
  session.reason = reason
}

export const hasCap = (name) =>
  session.mode === 'ready' && session.capabilities.includes(name)

export const sessionUnavailableReason = (cap) => {
  if (session.mode !== 'ready') {
    return session.reason || SESSION_REASONS[session.mode] || SESSION_REASONS.readonly
  }
  return hasCap(cap) ? '' : `当前窗口会话缺少 ${cap} 权限`
}

const readJSONSafe = async (resp) => {
  try {
    return await resp.json()
  } catch (_) {
    return null
  }
}

// startJSONPost 把请求体序列化成字符串后立刻丢弃引用，避免凭证在闭包里多留一份。
//
// keepalive 只给「关闭窗口时把脏文件刷出去」用：页面卸载后请求仍会被送出去，
// 代价是浏览器对 keepalive 请求体有大小配额，超限会直接拒绝——超限就如实放弃，
// 不在这里偷偷换成别的通道。
export function startJSONPost(path, payload, { keepalive = false } = {}) {
  let body = JSON.stringify(payload)
  payload = null
  try {
    return fetch(path, {
      method: 'POST',
      credentials: 'same-origin',
      cache: 'no-store',
      keepalive,
      headers: { 'Content-Type': 'application/json' },
      body,
    })
  } finally {
    body = ''
  }
}

export async function readJSONResponse(respPromise) {
  const resp = await respPromise
  const data = await readJSONSafe(resp)
  return {
    resp,
    data,
    code: data && data.code ? String(data.code) : '',
    message: data && data.message ? String(data.message) : `HTTP ${resp.status}`,
  }
}

const isExactLoopbackOrigin = (o) => {
  const m = /^http:\/\/127\.0\.0\.1:([1-9][0-9]{0,4})$/.exec(o)
  return Boolean(m && Number(m[1]) <= 65535)
}

function startBootstrapExchange(token) {
  let payload = { bootstrap: token }
  token = ''
  try {
    return startJSONPost('/api/session', payload)
  } catch (err) {
    return Promise.reject(err)
  } finally {
    payload.bootstrap = ''
    payload = null
  }
}

// consumeBootstrapOnce 读走注入的一次性 bootstrap 并兑换 session。
//
// token 在发起请求前就清空全局与内存引用：即使兑换请求挂起或页面被审查，
// 内存里也已经没有可泄漏的凭证。
export function consumeBootstrapOnce({ onServiceStopping } = {}) {
  const pageOrigin = window.location ? String(window.location.origin || '') : ''
  let injected = window.__LABEX_UI_BOOTSTRAP__
  try {
    delete window.__LABEX_UI_BOOTSTRAP__
  } catch (_) {}
  try {
    if ('__LABEX_UI_BOOTSTRAP__' in window) window.__LABEX_UI_BOOTSTRAP__ = undefined
  } catch (_) {}

  if (injected == null) {
    setSessionState('readonly')
    return
  }

  const injectedOrigin =
    typeof injected === 'object' && !Array.isArray(injected) ? injected.origin : ''
  let token =
    typeof injected === 'object' && !Array.isArray(injected) && typeof injected.token === 'string'
      ? injected.token
      : ''
  try {
    if (typeof injected === 'object' && injected !== null && 'token' in injected) {
      injected.token = ''
    }
  } catch (_) {}
  injected = null

  if (
    !isExactLoopbackOrigin(pageOrigin) ||
    injectedOrigin !== pageOrigin ||
    token.length === 0 ||
    /\s/.test(token)
  ) {
    token = ''
    setSessionState(
      'rejected',
      [],
      '窗口来源 Origin 校验未通过，已忽略本次本地凭证（保持只读）',
    )
    return
  }

  setSessionState('exchanging')
  const respPromise = startBootstrapExchange(token)
  token = ''
  awaitSessionExchange(respPromise, onServiceStopping)
}

async function awaitSessionExchange(respPromise, onServiceStopping) {
  try {
    const { resp, data, code, message } = await readJSONResponse(respPromise)
    if (!resp.ok) {
      if (resp.status === 503 && code === 'service_stopping') {
        if (onServiceStopping) onServiceStopping()
        return
      }
      setSessionState('failed', [], `${message}；请关闭后重新从桌面窗口打开`)
    } else if (!data || data.authenticated !== true) {
      setSessionState('failed', [], '会话建立失败，当前保持只读')
    } else {
      setSessionState(
        'ready',
        Array.isArray(data.capabilities) ? data.capabilities.slice() : [],
        '',
      )
    }
  } catch (_) {
    setSessionState('failed', [], '无法兑换桌面窗口会话，当前保持只读')
  }
}

export const uiSession = readonly(session)
