// 本地账号状态、本地头像与认证动作：经由 daemon 代理（页面不直连云端、不持有 token）。
//
// 鉴权失败策略严格区分两组边界：
//   - HTTP 401 / code=session_expired|session_revoked|unauthorized -> 本机 UI 会话 cookie 失效，撤销本地会话；
//   - HTTP 400/409/422/429/503（密码错 / 422 验证码 / 用户名冲突）-> 仅属于云端认证错误，不得撤销本地会话。

import { computed, reactive, readonly } from 'vue'
import { SESSION_REASONS } from './labels.js'
import {
  readJSONResponse,
  sessionUnavailableReason,
  setSessionState,
  startJSONPost,
} from './useSession.js'

export const AVATAR_MAX_BYTES = 2 * 1024 * 1024
const AVATAR_ALLOWED_TYPES = new Set(['image/png', 'image/jpeg', 'image/webp'])
const AVATAR_ALLOWED_EXT = /\.(png|jpe?g|webp)$/i

const listeners = new Set()

const state = reactive({
  loaded: false,
  loading: false,
  submitting: false,
  captchaLoading: false,
  avatarSubmitting: false,
  loggedIn: false,
  userId: 0,
  username: '',
  displayName: '',
  serverUrl: '',
  defaultServerUrl: '',
  expiresAt: '',
  lastVerifyError: '',
  hasAvatar: false,
  avatarVersion: 0,
  captcha: null,
  feedback: null,
  modalOpen: false,
  modalMode: 'login',
})

const isLocalSessionInvalid = (resp, code) =>
  resp.status === 401 ||
  code === 'session_expired' ||
  code === 'session_revoked' ||
  code === 'unauthorized'

const isCaptchaError = (resp, code) =>
  resp.status === 422 ||
  code === 'account_captcha_required' ||
  code === 'account_captcha_invalid'

function applySnapshot(data) {
  const next = data && typeof data === 'object' ? data : {}
  state.loggedIn = Boolean(next.loggedIn)
  state.userId = Number(next.userId || 0)
  state.username = next.username || ''
  state.displayName = next.displayName || ''
  if (next.defaultServerUrl) state.defaultServerUrl = next.defaultServerUrl
  if (next.serverUrl) {
    state.serverUrl = next.serverUrl
  } else if (!state.loggedIn) {
    state.serverUrl = ''
  }
  state.expiresAt = next.expiresAt || ''
  state.lastVerifyError = next.lastVerifyError || ''
  state.hasAvatar = Boolean(next.hasAvatar)
  state.avatarVersion = Number(next.avatarVersion || 0)
  state.loaded = true
}

function notifyChange() {
  for (const fn of listeners) {
    try {
      fn(uiAccount)
    } catch (_) {}
  }
}

export function onAccountChange(fn) {
  if (typeof fn !== 'function') return () => {}
  listeners.add(fn)
  return () => listeners.delete(fn)
}

export function clearAccountFeedback() {
  state.feedback = null
}

export function setAccountFeedback(kind, message) {
  state.feedback = message ? { kind, message } : null
}

export function applyAuthenticatedAccount(data, message = '授权登录成功，已安全保存登录凭据。') {
  applySnapshot(data)
  state.captcha = null
  state.feedback = { kind: 'info', message }
  notifyChange()
}

export function openAccountModal(mode = 'login') {
  state.modalMode = mode === 'register' ? 'register' : 'login'
  state.feedback = null
  state.modalOpen = true
}

export function closeAccountModal() {
  state.modalOpen = false
}

export const accountAvatarUrl = computed(() =>
  state.loggedIn && state.hasAvatar ? `/api/account/avatar?v=${state.avatarVersion || 1}` : '',
)

export const accountInitial = computed(() => {
  const name = (state.displayName || state.username || '').trim()
  return name ? name.slice(0, 1).toUpperCase() : ''
})

export async function loadAccountState() {
  if (sessionUnavailableReason('settings')) return false
  state.loading = true
  try {
    const resp = await fetch('/api/account/state', {
      credentials: 'same-origin',
      cache: 'no-store',
    })
    const data = await resp.json().catch(() => null)
    if (!resp.ok || !data) {
      if (isLocalSessionInvalid(resp, data && data.code)) {
        setSessionState('revoked', [], SESSION_REASONS.revoked)
      } else {
        state.feedback = {
          kind: 'danger',
          message: (data && data.message) || `读取账号状态失败（HTTP ${resp.status}）`,
        }
      }
      return false
    }
    applySnapshot(data)
    return true
  } catch (err) {
    state.feedback = { kind: 'danger', message: `无法读取账号状态：${err.message}` }
    return false
  } finally {
    state.loading = false
  }
}

export async function fetchCaptcha(serverUrl, scene = 'login') {
  if (sessionUnavailableReason('settings') || state.captchaLoading) return false
  state.captchaLoading = true
  try {
    const query = new URLSearchParams({ scene })
    if (serverUrl && serverUrl.trim()) query.set('serverUrl', serverUrl.trim())
    const resp = await fetch(`/api/account/captcha?${query.toString()}`, {
      credentials: 'same-origin',
      cache: 'no-store',
    })
    const data = await resp.json().catch(() => null)
    if (!resp.ok || !data || !data.captchaId || !data.imageUrl) {
      if (isLocalSessionInvalid(resp, data && data.code)) {
        setSessionState('revoked', [], SESSION_REASONS.revoked)
      } else {
        state.feedback = {
          kind: 'danger',
          message: (data && data.message) || '获取图形验证码失败',
        }
      }
      return false
    }
    state.captcha = {
      captchaId: data.captchaId,
      imageUrl: data.imageUrl,
      expiresInSeconds: Number(data.expiresInSeconds || 120),
    }
    return true
  } catch (err) {
    state.feedback = { kind: 'danger', message: `获取图形验证码失败：${err.message}` }
    return false
  } finally {
    state.captchaLoading = false
  }
}

async function submitAuth(endpoint, payload, scene, actionLabel) {
  if (sessionUnavailableReason('settings') || state.submitting) return false
  state.submitting = true
  state.feedback = { kind: 'info', message: `正在${actionLabel}…` }
  let needCaptcha = false
  try {
    const { resp, data, code, message } = await readJSONResponse(startJSONPost(endpoint, payload))
    if (resp.ok && data) {
      applySnapshot(data)
      state.captcha = null
      state.feedback = { kind: 'info', message: `${actionLabel}成功，已安全保存登录凭据。` }
      notifyChange()
      return true
    }
    if (isLocalSessionInvalid(resp, code)) {
      setSessionState('revoked', [], SESSION_REASONS.revoked)
      state.feedback = { kind: 'danger', message: SESSION_REASONS.revoked }
      return false
    }
    needCaptcha = isCaptchaError(resp, code)
    state.feedback = {
      kind: 'danger',
      message: message || `${actionLabel}失败（HTTP ${resp.status}）`,
    }
  } catch (err) {
    state.feedback = { kind: 'danger', message: `${actionLabel}失败：${err.message}` }
    return false
  } finally {
    state.submitting = false
  }
  if (needCaptcha) {
    await fetchCaptcha(payload.serverUrl || state.serverUrl || state.defaultServerUrl || '', scene)
  }
  return false
}

export function loginAccount(payload) {
  return submitAuth('/api/account/login', payload, 'login', '登录')
}

export function registerAccount(payload) {
  return submitAuth('/api/account/register', payload, 'register', '创建工作间')
}

export async function logoutAccount() {
  if (sessionUnavailableReason('settings') || state.submitting) return false
  state.submitting = true
  try {
    const { resp, data, code, message } = await readJSONResponse(
      startJSONPost('/api/account/logout', {}),
    )
    if (resp.ok && data) {
      applySnapshot(data)
      state.captcha = null
      state.feedback = { kind: 'info', message: '已退出登录并清除本机账号凭据。' }
      notifyChange()
      return true
    }
    if (isLocalSessionInvalid(resp, code)) {
      setSessionState('revoked', [], SESSION_REASONS.revoked)
      state.feedback = { kind: 'danger', message: SESSION_REASONS.revoked }
    } else {
      state.feedback = { kind: 'danger', message: message || '退出登录失败' }
    }
    return false
  } catch (err) {
    state.feedback = { kind: 'danger', message: `退出登录失败：${err.message}` }
    return false
  } finally {
    state.submitting = false
  }
}

export async function uploadAccountAvatar(file) {
  if (sessionUnavailableReason('settings') || state.avatarSubmitting) return false
  if (!file) return false
  if (file.size > AVATAR_MAX_BYTES) {
    state.feedback = { kind: 'danger', message: '头像图片不能超过 2 MB' }
    return false
  }
  const hasValidType = file.type ? AVATAR_ALLOWED_TYPES.has(file.type) : AVATAR_ALLOWED_EXT.test(file.name || '')
  if (!hasValidType) {
    state.feedback = { kind: 'danger', message: '仅支持 PNG、JPEG 或 WebP 格式的本地图片' }
    return false
  }

  state.avatarSubmitting = true
  state.feedback = null
  try {
    const resp = await fetch('/api/account/avatar', {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': file.type || 'application/octet-stream' },
      body: file,
    })
    const data = await resp.json().catch(() => null)
    if (!resp.ok || !data) {
      const code = data && data.code ? String(data.code) : ''
      if (isLocalSessionInvalid(resp, code)) {
        setSessionState('revoked', [], SESSION_REASONS.revoked)
      }
      state.feedback = {
        kind: 'danger',
        message: (data && data.message) || `设置头像失败（HTTP ${resp.status}）`,
      }
      return false
    }
    state.hasAvatar = Boolean(data.hasAvatar)
    state.avatarVersion = Number(data.avatarVersion || Date.now())
    state.feedback = { kind: 'info', message: '已更新本机头像（仅在本机保存展示）。' }
    notifyChange()
    return true
  } catch (err) {
    state.feedback = { kind: 'danger', message: `设置头像失败：${err.message}` }
    return false
  } finally {
    state.avatarSubmitting = false
  }
}

export async function clearAccountAvatar() {
  if (sessionUnavailableReason('settings') || state.avatarSubmitting) return false
  state.avatarSubmitting = true
  state.feedback = null
  try {
    const { resp, data, code, message } = await readJSONResponse(
      startJSONPost('/api/account/avatar/clear', {}),
    )
    if (resp.ok && data) {
      state.hasAvatar = Boolean(data.hasAvatar)
      state.avatarVersion = Number(data.avatarVersion || 0)
      state.feedback = { kind: 'info', message: '已恢复默认头像。' }
      notifyChange()
      return true
    }
    if (isLocalSessionInvalid(resp, code)) {
      setSessionState('revoked', [], SESSION_REASONS.revoked)
      state.feedback = { kind: 'danger', message: SESSION_REASONS.revoked }
    } else {
      state.feedback = { kind: 'danger', message: message || '清除头像失败' }
    }
    return false
  } catch (err) {
    state.feedback = { kind: 'danger', message: `清除头像失败：${err.message}` }
    return false
  } finally {
    state.avatarSubmitting = false
  }
}

export const uiAccount = readonly(state)
