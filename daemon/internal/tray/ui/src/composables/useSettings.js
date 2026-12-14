// 设置页状态与动作：配对、解除配对、读写设置、存储清理。
//
// 配对码原样交给后端：去连字符、转大写与 8 位校验都在 PairingClient.Pair 里，
// UI 不再实现一遍。动作需要 pair / settings 权限，401 一律撤销会话且不重试兑换。

import { reactive, readonly } from 'vue'
import { SESSION_REASONS } from './labels.js'
import {
  readJSONResponse,
  sessionUnavailableReason,
  setSessionState,
  startJSONPost,
} from './useSession.js'
import { refreshStatus } from './useDesktopState.js'

export const CLEAN_TARGETS = {
  statsAll: { target: 'stats', scope: 'all', label: '清理全部统计历史' },
  stats30d: { target: 'stats', scope: '30d', label: '清理 30 天前的统计历史' },
  stats90d: { target: 'stats', scope: '90d', label: '清理 90 天前的统计历史' },
  uiCache: { target: 'ui-cache', scope: '', label: '清理 UI 缓存' },
}

const state = reactive({
  settings: null,
  loading: false,
  error: '',
  pairSubmitting: false,
  pairFeedback: null,
  unpairConfirmOpen: false,
  unpairSubmitting: false,
  unpairFeedback: null,
  settingsSubmitting: false,
  settingsFeedback: null,
  projectStorageSubmitting: false,
  projectStorageFeedback: null,
  cleanConfirmKey: '',
  cleanSubmitting: false,
  cleanFeedback: null,
})

const isUnauthenticated = (resp, code) =>
  resp.status === 401 ||
  code === 'session_expired' ||
  code === 'session_revoked' ||
  code === 'unauthorized'

async function runSettingsAction(path, payload, { flagKey, feedbackKey, pendingMsg, prefix, onSuccess }) {
  state[flagKey] = true
  state[feedbackKey] = { kind: 'info', message: pendingMsg }
  try {
    const { resp, data, code, message } = await readJSONResponse(startJSONPost(path, payload))
    if (resp.ok) {
      onSuccess(data)
      return
    }
    if (isUnauthenticated(resp, code)) {
      setSessionState('revoked', [], SESSION_REASONS.revoked)
      state.unpairConfirmOpen = false
      state.cleanConfirmKey = ''
    }
    state[feedbackKey] = {
      kind: 'danger',
      message: isUnauthenticated(resp, code) ? SESSION_REASONS.revoked : message || `${prefix}（HTTP ${resp.status}）`,
    }
  } catch (err) {
    state[feedbackKey] = { kind: 'danger', message: `${prefix}：${err.message}` }
  } finally {
    state[flagKey] = false
  }
}

export async function loadSettings() {
  state.loading = true
  try {
    const resp = await fetch('/api/settings', { credentials: 'same-origin', cache: 'no-store' })
    const data = await resp.json().catch(() => null)
    if (!resp.ok || !data) {
      if (isUnauthenticated(resp, data && data.code)) {
        setSessionState('revoked', [], SESSION_REASONS.revoked)
      }
      state.error = (data && data.message) || `HTTP ${resp.status}`
      return
    }
    state.settings = data
    state.error = ''
  } catch (err) {
    state.error = `无法读取设置：${err.message}`
  } finally {
    state.loading = false
  }
}

export const pairDevice = (serverUrl, code) => {
  if (sessionUnavailableReason('pair') || state.pairSubmitting) return
  return runSettingsAction(
    '/api/pair',
    { serverUrl, code },
    {
      flagKey: 'pairSubmitting',
      feedbackKey: 'pairFeedback',
      pendingMsg: '正在向服务端注册本机…',
      prefix: '配对失败',
      onSuccess: () => {
        state.pairFeedback = { kind: 'info', message: '配对成功，状态视图已刷新。' }
        refreshStatus({ manual: false })
      },
    },
  )
}

export const openUnpairConfirm = () => {
  if (sessionUnavailableReason('pair') || state.unpairSubmitting) return
  state.unpairConfirmOpen = true
  state.unpairFeedback = null
}

export const cancelUnpairConfirm = () => {
  state.unpairConfirmOpen = false
}

export const unpairDevice = () => {
  if (sessionUnavailableReason('pair') || state.unpairSubmitting) return
  return runSettingsAction(
    '/api/unpair',
    {},
    {
      flagKey: 'unpairSubmitting',
      feedbackKey: 'unpairFeedback',
      pendingMsg: '正在删除本机凭据…',
      prefix: '解除配对失败',
      onSuccess: () => {
        state.unpairConfirmOpen = false
        state.unpairFeedback = {
          kind: 'info',
          message: '本机凭据已删除；服务端设备记录需在网页端吊销。',
        }
        refreshStatus({ manual: false })
      },
    },
  )
}

export const updateSettings = (update) => {
  if (sessionUnavailableReason('settings') || state.settingsSubmitting) return
  return runSettingsAction(
    '/api/settings',
    update,
    {
      flagKey: 'settingsSubmitting',
      feedbackKey: 'settingsFeedback',
      pendingMsg: '正在写入设置…',
      prefix: '写入设置失败',
      onSuccess: (data) => {
        state.settingsFeedback = {
          kind: 'info',
          message: data && data.restartRequired
            ? '存储位置已写入，需要重启后台服务后生效。'
            : (data && data.message) || '设置已保存。',
        }
        return loadSettings()
      },
    },
  )
}

export const updateProjectStorageDir = (projectStorageDir) => {
  if (sessionUnavailableReason('settings') || state.projectStorageSubmitting) return
  return runSettingsAction(
    '/api/settings',
    { projectStorageDir },
    {
      flagKey: 'projectStorageSubmitting',
      feedbackKey: 'projectStorageFeedback',
      pendingMsg: '正在保存云端项目存储位置…',
      prefix: '修改存储位置失败',
      onSuccess: (data) => {
        state.projectStorageFeedback = {
          kind: 'info',
          message: (data && data.message) || '云端项目存储位置已保存，仅影响之后的下载，不会迁移已下载项目。',
        }
        return loadSettings()
      },
    },
  )
}

export const openCleanConfirm = (key) => {
  if (sessionUnavailableReason('settings') || state.cleanSubmitting) return
  if (!Object.prototype.hasOwnProperty.call(CLEAN_TARGETS, key)) return
  state.cleanConfirmKey = key
  state.cleanFeedback = null
}

export const cancelCleanConfirm = () => {
  state.cleanConfirmKey = ''
}

export const confirmClean = () => {
  const spec = CLEAN_TARGETS[state.cleanConfirmKey]
  if (!spec || sessionUnavailableReason('settings') || state.cleanSubmitting) return
  const payload = spec.scope ? { target: spec.target, scope: spec.scope } : { target: spec.target }
  return runSettingsAction(
    '/api/storage/clean',
    payload,
    {
      flagKey: 'cleanSubmitting',
      feedbackKey: 'cleanFeedback',
      pendingMsg: `正在${spec.label}…`,
      prefix: '清理失败',
      onSuccess: (data) => {
        state.cleanConfirmKey = ''
        state.cleanFeedback = { kind: 'info', message: `${spec.label}完成。` }
        if (state.settings && data && data.usage) {
          state.settings = { ...state.settings, usage: data.usage }
        }
      },
    },
  )
}

export const uiSettings = readonly(state)
