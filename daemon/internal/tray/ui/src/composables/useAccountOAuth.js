// 云端认证能力探测（邀请码 / 第三方登录提供方）与桌面端 OAuth 授权流轮询。
import { reactive, readonly } from 'vue'
import { SESSION_REASONS } from './labels.js'
import { applyAuthenticatedAccount, setAccountFeedback } from './useAccount.js'
import {
  readJSONResponse,
  sessionUnavailableReason,
  setSessionState,
  startJSONPost,
} from './useSession.js'

export const OAUTH_POLL_INTERVAL_MS = 1000
export const OAUTH_POLL_MAX_ATTEMPTS = 180

const authConfigState = reactive({
  loaded: false,
  loading: false,
  serverUrl: '',
  inviteCodeEnabled: false,
  oauthProviders: [],
  desktopOAuthSupported: false,
  error: '',
})

const oauthFlowState = reactive({
  pending: false,
  provider: '',
  attemptId: '',
  message: '',
})

let pollTimer = null
let pollSeq = 0

function stopPollingTimer() {
  if (pollTimer !== null) {
    clearTimeout(pollTimer)
    pollTimer = null
  }
}

export function resetOAuthState() {
  pollSeq++
  stopPollingTimer()
  oauthFlowState.pending = false
  oauthFlowState.provider = ''
  oauthFlowState.attemptId = ''
  oauthFlowState.message = ''
}

export async function loadAuthConfig(serverUrl = '') {
  if (sessionUnavailableReason('settings')) return false
  authConfigState.loading = true
  authConfigState.error = ''
  try {
    const query = new URLSearchParams()
    if (serverUrl && serverUrl.trim()) query.set('serverUrl', serverUrl.trim())
    const suffix = query.toString() ? `?${query.toString()}` : ''
    const resp = await fetch(`/api/account/config${suffix}`, {
      credentials: 'same-origin',
      cache: 'no-store',
    })
    const data = await resp.json().catch(() => null)
    if (!resp.ok || !data) {
      if (resp.status === 401 || (data && data.code === 'session_revoked')) {
        setSessionState('revoked', [], SESSION_REASONS.revoked)
      }
      authConfigState.error = (data && data.message) || '获取认证配置失败'
      return false
    }
    authConfigState.inviteCodeEnabled = Boolean(data.inviteCodeEnabled)
    authConfigState.oauthProviders = Array.isArray(data.oauthProviders) ? data.oauthProviders : []
    authConfigState.desktopOAuthSupported = Boolean(data.desktopOAuthSupported)
    authConfigState.serverUrl = data.resolvedServerUrl || serverUrl || ''
    authConfigState.error = data.error || ''
    authConfigState.loaded = true
    return true
  } catch (err) {
    authConfigState.error = `无法探测认证配置：${err.message}`
    return false
  } finally {
    authConfigState.loading = false
  }
}

async function pollOAuthAttempt(attemptId, mySeq, attemptCount, onSuccess) {
  if (mySeq !== pollSeq || !oauthFlowState.pending || oauthFlowState.attemptId !== attemptId) return
  if (sessionUnavailableReason('settings')) {
    resetOAuthState()
    return
  }
  if (attemptCount >= OAUTH_POLL_MAX_ATTEMPTS) {
    resetOAuthState()
    setAccountFeedback('danger', '第三方登录等待超时，请重试。')
    return
  }
  try {
    const resp = await fetch(`/api/account/oauth/status?attemptId=${encodeURIComponent(attemptId)}`, {
      credentials: 'same-origin',
      cache: 'no-store',
    })
    const data = await resp.json().catch(() => null)
    if (mySeq !== pollSeq) return
    if (resp.status === 401) {
      setSessionState('revoked', [], SESSION_REASONS.revoked)
      resetOAuthState()
      setAccountFeedback('danger', SESSION_REASONS.revoked)
      return
    }
    if (resp.ok && data) {
      if (data.status === 'succeeded' && data.account) {
        resetOAuthState()
        applyAuthenticatedAccount(data.account)
        if (typeof onSuccess === 'function') onSuccess(data.account)
        return
      }
      if (data.status === 'failed' || data.status === 'cancelled') {
        const msg = data.message || '第三方登录未完成'
        const isCancel = data.status === 'cancelled'
        resetOAuthState()
        setAccountFeedback(isCancel ? 'info' : 'danger', msg)
        return
      }
    }
  } catch (_) {}
  pollTimer = setTimeout(() => pollOAuthAttempt(attemptId, mySeq, attemptCount + 1, onSuccess), OAUTH_POLL_INTERVAL_MS)
}

export async function startOAuthLogin(provider, serverUrl = '', { onSuccess } = {}) {
  if (sessionUnavailableReason('settings') || oauthFlowState.pending) return false
  resetOAuthState()
  const mySeq = ++pollSeq
  oauthFlowState.pending = true
  oauthFlowState.provider = provider
  oauthFlowState.message = `正在拉起系统浏览器进行 ${provider === 'github' ? 'GitHub' : 'Google'} 授权…`
  try {
    const payload = { provider }
    if (serverUrl && serverUrl.trim()) payload.serverUrl = serverUrl.trim()
    const { resp, data, code, message } = await readJSONResponse(
      startJSONPost('/api/account/oauth/start', payload),
    )
    if (!resp.ok || !data || !data.attemptId) {
      resetOAuthState()
      if (resp.status === 401 || code === 'session_revoked') {
        setSessionState('revoked', [], SESSION_REASONS.revoked)
        setAccountFeedback('danger', SESSION_REASONS.revoked)
      } else {
        setAccountFeedback('danger', message || `发起第三方登录失败（HTTP ${resp.status}）`)
      }
      return false
    }
    oauthFlowState.attemptId = data.attemptId
    oauthFlowState.message = `请在浏览器中完成 ${provider === 'github' ? 'GitHub' : 'Google'} 授权，完成后将自动登录…`
    pollTimer = setTimeout(() => pollOAuthAttempt(data.attemptId, mySeq, 0, onSuccess), OAUTH_POLL_INTERVAL_MS)
    return true
  } catch (err) {
    resetOAuthState()
    setAccountFeedback('danger', `发起第三方登录失败：${err.message}`)
    return false
  }
}

export async function cancelOAuthLogin() {
  const attemptId = oauthFlowState.attemptId
  resetOAuthState()
  setAccountFeedback('info', '已取消第三方登录。')
  if (!attemptId || sessionUnavailableReason('settings')) return true
  try {
    await readJSONResponse(startJSONPost('/api/account/oauth/cancel', { attemptId }))
  } catch (_) {}
  return true
}

export const uiAuthConfig = readonly(authConfigState)
export const uiOAuthFlow = readonly(oauthFlowState)
