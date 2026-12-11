// 编辑器标签、脏标记、保存与轮询。
//
// 保存策略（设计 §5.3）：Ctrl+S 立即存、停止输入 1.5 秒自动存、切换/关闭标签立即存。
// 保存失败只在标签上标红点并写状态栏，**不重试**：自动重试可能覆盖磁盘上更新的内容。
// 轮询（设计 §5.4）：有未保存改动时不拉当前文件，否则会冲掉编辑。

import { computed, reactive, readonly } from 'vue'
import { SESSION_REASONS } from './labels.js'
import { isLargeFile, languageForPath } from './languages.js'
import { readJSONResponse, sessionUnavailableReason, setSessionState, startJSONPost } from './useSession.js'

export const AUTOSAVE_IDLE_MS = 1500
export const EDITOR_POLL_MS = 2000

const state = reactive({
  // { id, projectId, path, language, content, savedContent, dirty, saving, saveError, saveMessage, mtime, size }
  tabs: [],
  activeId: '',
  statusMessage: '',
  cursor: { line: 1, column: 1 },
  loading: false,
  error: '',
})

const autosaveTimers = new Map()

export const tabIdOf = (projectId, path) => `${projectId}:${path}`

const isUnauthenticated = (resp, code) =>
  resp.status === 401 ||
  code === 'session_expired' ||
  code === 'session_revoked' ||
  code === 'unauthorized'

const findTab = (id) => state.tabs.find((tab) => tab.id === id) || null

const clearAutosave = (id) => {
  const timer = autosaveTimers.get(id)
  if (timer) {
    clearTimeout(timer)
    autosaveTimers.delete(id)
  }
}

const scheduleAutosave = (id) => {
  clearAutosave(id)
  autosaveTimers.set(
    id,
    setTimeout(() => {
      autosaveTimers.delete(id)
      saveTab(id)
    }, AUTOSAVE_IDLE_MS),
  )
}

async function fetchFile(projectId, path, mtime) {
  const query = new URLSearchParams({ projectId: String(projectId), path })
  if (mtime) query.set('mtime', String(mtime))
  const resp = await fetch(`/api/workspace/file?${query.toString()}`, {
    credentials: 'same-origin',
    cache: 'no-store',
  })
  if (resp.status === 304) return { notModified: true, resp, data: null }
  const data = await resp.json().catch(() => null)
  return { notModified: false, resp, data }
}

// openFile 打开（或切到）一个文件；切换前先把当前脏标签存掉。
export async function openFile({ projectId, path }) {
  const reason = sessionUnavailableReason('workspace-read')
  if (reason) {
    state.error = reason
    return
  }
  const id = tabIdOf(projectId, path)
  const existing = findTab(id)
  if (existing) {
    await activateTab(id)
    return
  }

  state.loading = true
  try {
    const { resp, data } = await fetchFile(projectId, path, '')
    const code = data && data.code ? String(data.code) : ''
    if (!resp.ok || !data) {
      if (isUnauthenticated(resp, code)) setSessionState('revoked', [], SESSION_REASONS.revoked)
      state.error = (data && data.message) || `HTTP ${resp.status}`
      return
    }
    // 切换文件前先保存当前脏标签。
    const current = findTab(state.activeId)
    if (current && current.dirty) await saveTab(current.id)

    state.tabs = [
      ...state.tabs,
      {
        id,
        projectId,
        path: data.path || path,
        language: languageForPath(data.path || path),
        content: data.content || '',
        savedContent: data.content || '',
        dirty: false,
        saving: false,
        saveError: false,
        saveMessage: '',
        mtime: data.mtime || 0,
        size: data.size || 0,
        // Monaco 对超过 20 MB 或 30 万行的 model 永久关闭语法着色与折叠。
        // 这里只记录事实，由状态栏向用户解释，不改编辑器行为。
        largeFile: isLargeFile(data.content || ''),
      },
    ]
    state.activeId = id
    state.error = ''
    state.statusMessage = ''
  } catch (err) {
    state.error = `无法打开文件：${err.message}`
  } finally {
    state.loading = false
  }
}

// activateTab 切换标签；离开脏标签前立即保存。
export async function activateTab(id) {
  const current = findTab(state.activeId)
  if (current && current.id !== id && current.dirty) {
    await saveTab(current.id)
  }
  if (findTab(id)) state.activeId = id
}

// closeTab 关闭标签；脏标签先保存。
export async function closeTab(id) {
  const tab = findTab(id)
  if (!tab) return
  clearAutosave(id)
  if (tab.dirty) await saveTab(id)
  const index = state.tabs.findIndex((item) => item.id === id)
  const next = state.tabs.filter((item) => item.id !== id)
  state.tabs = next
  if (state.activeId === id) {
    const fallback = next[Math.min(index, next.length - 1)]
    state.activeId = fallback ? fallback.id : ''
  }
}

// updateContent 记入编辑内容并重新计时自动保存。
export function updateContent(id, content) {
  const tab = findTab(id)
  if (!tab) return
  tab.content = content
  tab.dirty = content !== tab.savedContent
  if (tab.dirty) {
    scheduleAutosave(id)
  } else {
    clearAutosave(id)
  }
}

// saveTab 立即保存；失败只标记，不重试。
//
// unload=true 只在关闭窗口时用：请求带 keepalive，页面卸载后仍会送出。
export async function saveTab(id, { unload = false } = {}) {
  const tab = findTab(id)
  if (!tab || tab.saving) return
  const reason = sessionUnavailableReason('workspace-write')
  if (reason) {
    tab.saveError = true
    tab.saveMessage = reason
    state.statusMessage = reason
    return
  }
  clearAutosave(id)

  // 写盘的是发起这一刻的内容：保存飞行期间用户可能继续输入，
  // 那部分没有落盘，必须仍然算脏，否则下次自动保存不会把它写出去。
  const contentToSave = tab.content
  tab.saving = true
  try {
    const { resp, data, code, message } = await readJSONResponse(
      startJSONPost(
        '/api/workspace/file',
        {
          projectId: tab.projectId,
          path: tab.path,
          content: contentToSave,
        },
        { keepalive: unload },
      ),
    )
    if (resp.ok) {
      tab.savedContent = contentToSave
      tab.dirty = tab.content !== tab.savedContent
      tab.saveError = false
      tab.saveMessage = ''
      if (data && typeof data.mtime === 'number') tab.mtime = data.mtime
      if (data && typeof data.size === 'number') tab.size = data.size
      state.statusMessage = tab.dirty ? '已保存，新的改动待保存。' : '已保存。'
      return
    }
    if (isUnauthenticated(resp, code)) setSessionState('revoked', [], SESSION_REASONS.revoked)
    // 不重试：磁盘上可能已经有更新的内容。
    tab.saveError = true
    tab.saveMessage = message || `保存失败（HTTP ${resp.status}）`
    state.statusMessage = tab.saveMessage
  } catch (err) {
    tab.saveError = true
    tab.saveMessage = `保存失败：${err.message}`
    state.statusMessage = tab.saveMessage
  } finally {
    tab.saving = false
  }
}

export const saveActive = () => {
  const tab = findTab(state.activeId)
  return tab ? saveTab(tab.id) : Promise.resolve()
}

// saveAllDirty 保存全部脏标签；unload=true 时按关闭窗口的通道发请求。
export const saveAllDirty = ({ unload = false } = {}) =>
  Promise.all(
    state.tabs.filter((tab) => tab.dirty).map((tab) => saveTab(tab.id, { unload })),
  )

// pollActiveFile 轮询当前文件：脏文件跳过，mtime 未变（304）不重绘。
export async function pollActiveFile() {
  const tab = findTab(state.activeId)
  if (!tab || tab.dirty || tab.saving) return
  if (sessionUnavailableReason('workspace-read')) return
  try {
    const { notModified, resp, data } = await fetchFile(tab.projectId, tab.path, tab.mtime)
    if (notModified) return
    const code = data && data.code ? String(data.code) : ''
    if (!resp.ok || !data) {
      if (isUnauthenticated(resp, code)) setSessionState('revoked', [], SESSION_REASONS.revoked)
      return
    }
    // 轮询期间用户可能已经开始编辑：内容只在仍然干净时替换。
    if (tab.dirty) return
    tab.content = data.content || ''
    tab.savedContent = tab.content
    tab.mtime = data.mtime || tab.mtime
    tab.size = data.size || tab.size
    tab.largeFile = isLargeFile(tab.content)
  } catch (_) {
    // 轮询失败不打扰用户：下一轮再试。
  }
}

export function setCursor(line, column) {
  state.cursor = { line, column }
}

export const activeTab = computed(() => findTab(state.activeId))

export const uiEditor = readonly(state)
