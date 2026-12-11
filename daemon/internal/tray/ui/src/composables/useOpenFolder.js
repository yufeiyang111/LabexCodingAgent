// 「打开文件夹」对话框的状态与动作。
//
// 云端项目来自 config.json 的 bindings，本地文件夹来自 config.json 的 localFolders；
// 两类都走 GET /api/workspaces，这里是前端唯一的读取入口。
//
// 选中后的顺序固定：本地文件夹先 touch（刷新最近打开时间）→ 通知工作台切过去。
// 云端项目不 touch：它的绑定由同步维护，这里不该改它。

import { computed, reactive, readonly } from 'vue'
import { SESSION_REASONS } from './labels.js'
import { uiState } from './useDesktopState.js'
import {
  readJSONResponse,
  sessionUnavailableReason,
  setSessionState,
  startJSONPost,
} from './useSession.js'
import { workbenchHost } from './workbenchBridge.js'

export const RECENT_LIMIT = 5

// 上次打开的工作区 id 记在 localStorage：工作台挂载时优先恢复它，
// 不存在或已失效才退回第一个云端 binding。
export const WORKSPACE_KEY = 'labex-workbench-workspace'

export function readStoredWorkspaceId() {
  try {
    return window.localStorage.getItem(WORKSPACE_KEY) || ''
  } catch (_) {
    return ''
  }
}

export function storeWorkspaceId(id) {
  try {
    window.localStorage.setItem(WORKSPACE_KEY, String(id))
  } catch (_) {
    // 存不了就不存：恢复只是便利，不该因此报错。
  }
}

const state = reactive({
  open: false,
  loading: false,
  // 系统目录选择器开着：请求会挂到用户选完，前端只显示「等待选择…」。
  picking: false,
  error: '',
  cloud: [],
  local: [],
})

const isUnauthenticated = (resp, code) =>
  resp.status === 401 ||
  code === 'session_expired' ||
  code === 'session_revoked' ||
  code === 'unauthorized'

const fail = (resp, code, message) => {
  if (isUnauthenticated(resp, code)) setSessionState('revoked', [], SESSION_REASONS.revoked)
  state.error = message
  return false
}

const post = (path, payload) => readJSONResponse(startJSONPost(path, payload))

// loadWorkspaces 拉一次完整列表（云端 + 本地）。
export async function loadWorkspaces() {
  const reason = sessionUnavailableReason('workspace-read')
  if (reason) {
    state.error = reason
    return false
  }
  state.loading = true
  try {
    const resp = await fetch('/api/workspaces', { credentials: 'same-origin', cache: 'no-store' })
    const data = await resp.json().catch(() => null)
    if (!resp.ok || !data) {
      return fail(resp, data && data.code ? String(data.code) : '', (data && data.message) || `HTTP ${resp.status}`)
    }
    state.cloud = Array.isArray(data.cloud) ? data.cloud : []
    state.local = Array.isArray(data.local) ? data.local : []
    state.error = ''
    return true
  } catch (err) {
    state.error = `无法读取工作区列表：${err.message}`
    return false
  } finally {
    state.loading = false
  }
}

export function openFolderDialog() {
  state.open = true
  state.error = ''
  return loadWorkspaces()
}

export function closeFolderDialog() {
  state.open = false
  state.error = ''
}

// pickFolder 弹系统目录选择器。
//
// 请求会一直挂到用户选完（后端是模态对话框），所以不设客户端超时；用户取消不是
// 错误，后端回 { cancelled: true }，这里什么都不做。
export async function pickFolder() {
  const reason = sessionUnavailableReason('workspace-write')
  if (reason) {
    state.error = reason
    return false
  }
  state.picking = true
  state.error = ''
  try {
    const { resp, data, code, message } = await post('/api/workspaces/pick', {})
    if (!resp.ok) return fail(resp, code, message)
    if (!data || data.cancelled || !data.path) return false
    return addLocalFolder(data.path)
  } catch (err) {
    state.error = `无法打开目录选择器：${err.message}`
    return false
  } finally {
    state.picking = false
  }
}

// addLocalFolder 登记一个本地目录并切过去。已登记过的同路径会复用原 id。
export async function addLocalFolder(path) {
  const reason = sessionUnavailableReason('workspace-write')
  if (reason) {
    state.error = reason
    return false
  }
  const { resp, data, code, message } = await post('/api/workspaces/local/add', { path })
  if (!resp.ok || !data) return fail(resp, code, message)
  await loadWorkspaces()
  return selectWorkspace(data.id, 'local')
}

export async function removeLocalFolder(id) {
  const reason = sessionUnavailableReason('workspace-write')
  if (reason) {
    state.error = reason
    return false
  }
  const { resp, code, message } = await post('/api/workspaces/local/remove', { id })
  if (!resp.ok) return fail(resp, code, message)
  return loadWorkspaces()
}

// selectWorkspace 选中一个工作区：本地先 touch，再交给工作台切换。
export async function selectWorkspace(id, kind) {
  if (kind === 'local') {
    const { resp, code, message } = await post('/api/workspaces/local/touch', { id })
    if (!resp.ok) return fail(resp, code, message)
  }
  state.open = false
  state.error = ''
  const host = workbenchHost.value
  if (host && host.selectWorkspace) host.selectWorkspace(id)
  return true
}

// recentFolders 是「文件 → 最近打开」子菜单的数据：按 lastOpenedAt 倒序取前 5 条。
export const recentFolders = computed(() => state.local.slice(0, RECENT_LIMIT))

// pickerSupported：只有 Windows 有系统目录选择器；Linux 本轮不做，隐藏「浏览…」。
export const pickerSupported = computed(
  () => Boolean(uiState.snapshot && uiState.snapshot.os === 'windows'),
)

export const uiOpenFolder = readonly(state)
