// 编辑器标签、脏标记、保存与轮询。
//
// 保存策略（设计 §5.3）：Ctrl+S 立即存、停止输入 1.5 秒自动存、切换/关闭标签立即存。
// 保存失败只在标签上标红点并写状态栏，**不重试**：自动重试可能覆盖磁盘上更新的内容。
// 轮询（设计 §5.4）：有未保存改动时不拉当前文件，否则会冲掉编辑。
//
// 网络请求在 useEditorIO.js；这里只管状态与策略。

import { computed, reactive, readonly } from 'vue'
import { SESSION_REASONS } from './labels.js'
import { isLargeFile, languageForPath } from './languages.js'
import { sessionUnavailableReason, setSessionState } from './useSession.js'
import { fetchFile, isUnauthenticated, pollTabFile, writeFile } from './useEditorIO.js'

export const AUTOSAVE_IDLE_MS = 1500
export const EDITOR_POLL_MS = 2000

// 缩进模式：按标签记忆，状态栏点击时在这三档之间循环。
export const INDENT_MODES = [
  { tabSize: 2, insertSpaces: true, label: '空格: 2' },
  { tabSize: 4, insertSpaces: true, label: '空格: 4' },
  { tabSize: 4, insertSpaces: false, label: 'Tab' },
]

const state = reactive({
  // { id, uid, projectId, path, language, content, savedContent, dirty, saving,
  //   saveError, saveMessage, mtime, size, largeFile, tabSize, insertSpaces }
  tabs: [],
  activeId: '',
  statusMessage: '',
  cursor: { line: 1, column: 1 },
  loading: false,
  error: '',
})

const autosaveTimers = new Map()

export const tabIdOf = (projectId, path) => `${projectId}:${path}`

// uid 是标签的稳定身份：id 跟着路径走，重命名会变；uid 不变，
// Monaco 的 model 才能在重命名后继续持有撤销栈与光标。
let tabSeq = 0
const nextUid = () => `tab-${++tabSeq}`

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

    const content = data.content || ''
    state.tabs = [
      ...state.tabs,
      {
        id,
        uid: nextUid(),
        projectId,
        path: data.path || path,
        language: languageForPath(data.path || path),
        content,
        savedContent: content,
        dirty: false,
        saving: false,
        saveError: false,
        saveMessage: '',
        mtime: data.mtime || 0,
        size: data.size || 0,
        // Monaco 对超过 20 MB 或 30 万行的 model 永久关闭语法着色与折叠。
        // 这里只记录事实，由状态栏向用户解释，不改编辑器行为。
        largeFile: isLargeFile(content),
        tabSize: INDENT_MODES[0].tabSize,
        insertSpaces: INDENT_MODES[0].insertSpaces,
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

// resetStatusWhenNoTabs 在标签全部关掉后把状态栏复位。
//
// 没有文件时光标行列与「已保存。」都是上一个文件的残留：用户看到的行号指向一个
// 已经不存在的编辑器。closeTab 与 closeTabsUnder 都要走这一段。
const resetStatusWhenNoTabs = () => {
  if (state.activeId !== '') return
  state.cursor = { line: 1, column: 1 }
  state.statusMessage = ''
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
  resetStatusWhenNoTabs()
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
    const { resp, data, code, message } = await writeFile({
      projectId: tab.projectId,
      path: tab.path,
      content: contentToSave,
      keepalive: unload,
    })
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
    const data = await pollTabFile(tab)
    if (!data) return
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

// retargetTabs 把 from 及其子目录下已打开的标签改到 to。
//
// 重命名目录时必须一起改，否则这些标签保存时会写到旧路径。uid 不变，
// Monaco 的 model 跟着标签走，撤销栈与光标不会丢。
export function retargetTabs(from, to) {
  if (!from || from === to) return
  const prefix = `${from}/`
  const remap = new Map()
  for (const tab of state.tabs) {
    let nextPath = ''
    if (tab.path === from) nextPath = to
    else if (tab.path.startsWith(prefix)) nextPath = `${to}${tab.path.slice(from.length)}`
    else continue
    remap.set(tab.id, tabIdOf(tab.projectId, nextPath))
    tab.path = nextPath
    tab.id = tabIdOf(tab.projectId, nextPath)
    tab.language = languageForPath(nextPath)
  }
  if (remap.has(state.activeId)) state.activeId = remap.get(state.activeId)
}

// closeAllTabs 关掉全部标签（关闭文件夹时用）；脏标签照旧先保存。
export async function closeAllTabs() {
  for (const tab of [...state.tabs]) {
    await closeTab(tab.id)
  }
}

// closeTabsUnder 关掉 path 及其子目录下已打开的标签（删除文件/目录后调用）。
export function closeTabsUnder(path) {
  if (!path) return
  const prefix = `${path}/`
  const gone = state.tabs.filter((tab) => tab.path === path || tab.path.startsWith(prefix))
  if (gone.length === 0) return
  const goneIds = new Set(gone.map((tab) => tab.id))
  for (const tab of gone) clearAutosave(tab.id)
  state.tabs = state.tabs.filter((tab) => !goneIds.has(tab.id))
  if (goneIds.has(state.activeId)) {
    const fallback = state.tabs[state.tabs.length - 1]
    state.activeId = fallback ? fallback.id : ''
  }
  resetStatusWhenNoTabs()
}

// cycleIndent 在 空格2 / 空格4 / Tab 之间循环；缩进按标签记忆。
export function cycleIndent(id) {
  const tab = findTab(id)
  if (!tab) return
  const index = INDENT_MODES.findIndex(
    (mode) => mode.tabSize === tab.tabSize && mode.insertSpaces === tab.insertSpaces,
  )
  const next = INDENT_MODES[(index + 1) % INDENT_MODES.length]
  tab.tabSize = next.tabSize
  tab.insertSpaces = next.insertSpaces
}

export function setCursor(line, column) {
  state.cursor = { line, column }
}

// setStatusMessage 供视图层写一次性提示（跳转行号、复制路径等）。
export function setStatusMessage(message) {
  state.statusMessage = message
}

export const activeTab = computed(() => findTab(state.activeId))

export const uiEditor = readonly(state)
