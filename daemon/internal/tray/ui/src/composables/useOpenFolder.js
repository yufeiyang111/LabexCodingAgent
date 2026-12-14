// 「打开文件夹」对话框与侧栏下拉共享的工作区状态与动作。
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
  uiSession,
} from './useSession.js'
import { workspaceKey } from './useWorkspaceFilter.js'
import { workbenchHost } from './workbenchBridge.js'

export const RECENT_LIMIT = 5
export const WORKSPACE_KEY = 'labex-workbench-workspace'

const state = reactive({
  open: false,
  focusSearch: false,
  loaded: false,
  loading: false,
  // 系统目录选择器开着：请求会挂到用户选完，前端只显示「等待选择…」。
  picking: false,
  error: '',
  cloud: [],
  local: [],
  selectedKey: '',
  currentId: '',
})

export function readStoredWorkspaceId() {
  try {
    return window.localStorage.getItem(WORKSPACE_KEY) || ''
  } catch (_) {
    return ''
  }
}

export function storeWorkspaceId(id) {
  const value = id === null || id === undefined ? '' : String(id)
  state.currentId = value
  try {
    window.localStorage.setItem(WORKSPACE_KEY, value)
  } catch (_) {
    // 存不了就不存：恢复只是便利，不该因此报错。
  }
}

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

function findByKey(key) {
  if (!key) return null
  if (key.startsWith('cloud:')) {
    const id = key.slice('cloud:'.length)
    const entry = state.cloud.find((item) => String(item.projectId) === id)
    return entry ? { kind: 'cloud', id: entry.projectId, entry } : null
  }
  if (key.startsWith('local:')) {
    const id = key.slice('local:'.length)
    const entry = state.local.find((item) => String(item.id) === id)
    return entry ? { kind: 'local', id: entry.id, entry } : null
  }
  return null
}

export const currentKey = computed(() => {
  const id = state.currentId
  if (!id) return ''
  const cloudMatch = state.cloud.find((item) => String(item.projectId) === id)
  if (cloudMatch) return workspaceKey(cloudMatch, 'cloud')
  const localMatch = state.local.find((item) => String(item.id) === id)
  if (localMatch) return workspaceKey(localMatch, 'local')
  const num = Number(id)
  if (!Number.isFinite(num)) return ''
  return num < 0 ? `local:${num}` : `cloud:${num}`
})

function ensureDefaultSelection({ reset = false } = {}) {
  if (!reset && state.selectedKey) {
    const existing = findByKey(state.selectedKey)
    if (existing && existing.entry.exists) return
  }
  const cur = currentKey.value ? findByKey(currentKey.value) : null
  if (cur && cur.entry.exists) {
    state.selectedKey = currentKey.value
    return
  }
  const firstCloud = state.cloud.find((item) => item.exists)
  if (firstCloud) {
    state.selectedKey = workspaceKey(firstCloud, 'cloud')
    return
  }
  const firstLocal = state.local.find((item) => item.exists)
  if (firstLocal) {
    state.selectedKey = workspaceKey(firstLocal, 'local')
    return
  }
  state.selectedKey = ''
}

// loadWorkspaces 拉一次完整列表（云端 + 本地）。
export async function loadWorkspaces() {
  state.currentId = readStoredWorkspaceId()
  const reason = sessionUnavailableReason('workspace-read')
  if (reason) {
    state.error = reason
    if (uiSession.mode !== 'exchanging') state.loaded = true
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
    ensureDefaultSelection()
    return true
  } catch (err) {
    state.error = `无法读取工作区列表：${err.message}`
    return false
  } finally {
    state.loading = false
    state.loaded = true
  }
}

export function openFolderDialog(options = {}) {
  state.currentId = readStoredWorkspaceId()
  state.open = true
  state.focusSearch = Boolean(options && options.focusSearch)
  state.error = ''
  ensureDefaultSelection({ reset: true })
  return loadWorkspaces()
}

export function closeFolderDialog() {
  state.open = false
  state.focusSearch = false
  state.error = ''
}

export function select(key) {
  const target = findByKey(key)
  if (!target || !target.entry.exists) return false
  state.selectedKey = key
  return true
}

export async function openSelected() {
  const target = findByKey(state.selectedKey)
  if (!target || !target.entry.exists) return false
  return selectWorkspace(target.id, target.kind)
}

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

// removeLocalFolder 从列表移除本地文件夹；若移除的是当前打开的工作区，
// 切到剩余第一条可用工作区（云端优先，其次本地），无剩余则回空态。
export async function removeLocalFolder(id) {
  const reason = sessionUnavailableReason('workspace-write')
  if (reason) {
    state.error = reason
    return false
  }
  const activeId = readStoredWorkspaceId() || state.currentId
  const wasCurrent = String(id) === activeId
  const { resp, code, message } = await post('/api/workspaces/local/remove', { id })
  if (!resp.ok) return fail(resp, code, message)
  await loadWorkspaces()
  if (wasCurrent) {
    const nextCloud = state.cloud.find((item) => item.exists)
    const nextLocal = state.local.find((item) => item.exists)
    const host = workbenchHost.value
    if (nextCloud) {
      storeWorkspaceId(nextCloud.projectId)
      if (host && host.selectWorkspace) host.selectWorkspace(nextCloud.projectId)
    } else if (nextLocal) {
      storeWorkspaceId(nextLocal.id)
      if (host && host.selectWorkspace) host.selectWorkspace(nextLocal.id)
    } else {
      storeWorkspaceId('')
      if (host && host.closeWorkspace) host.closeWorkspace()
    }
    ensureDefaultSelection({ reset: true })
  } else {
    ensureDefaultSelection()
  }
  return true
}

// selectWorkspace 选中一个工作区：本地先 touch，再交给工作台切换。
export async function selectWorkspace(id, kind) {
  if (kind === 'local') {
    const { resp, code, message } = await post('/api/workspaces/local/touch', { id })
    if (!resp.ok) return fail(resp, code, message)
  }
  state.open = false
  state.focusSearch = false
  state.error = ''
  storeWorkspaceId(id)
  const host = workbenchHost.value
  if (host && host.selectWorkspace) host.selectWorkspace(id)
  return true
}

export const recentFolders = computed(() => state.local.slice(0, RECENT_LIMIT))

export const pickerSupported = computed(
  () => Boolean(uiState.snapshot && uiState.snapshot.os === 'windows'),
)

export const uiOpenFolder = readonly(state)
