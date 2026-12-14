// 编辑器标签、脏标记与会话内定位状态；保存/还原/轮询策略在 useEditorSave.js，网络请求在 useEditorIO.js。

import { computed, reactive, readonly } from 'vue'
import { languageForPath } from './languages.js'
import { fetchFreshFile } from './useEditorIO.js'
import { applyDiskContent, AUTOSAVE_IDLE_MS, createEditorSaver, EDITOR_POLL_MS } from './useEditorSave.js'
import { sessionUnavailableReason } from './useSession.js'

export { AUTOSAVE_IDLE_MS, EDITOR_POLL_MS }
export const CLOSED_TABS_MAX = 20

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
  closedCount: 0,
})

let closedTabs = []

function pushClosedTab(tab) {
  if (!tab || !tab.path) return
  closedTabs = closedTabs.filter((item) => item.id !== tab.id)
  closedTabs.push({
    id: tab.id,
    projectId: tab.projectId,
    path: tab.path,
    cursor: tab.cursor ? { line: tab.cursor.line, column: tab.cursor.column } : { line: 1, column: 1 },
    scrollTop: tab.scrollTop || 0,
  })
  if (closedTabs.length > CLOSED_TABS_MAX) {
    closedTabs = closedTabs.slice(-CLOSED_TABS_MAX)
  }
  state.closedCount = closedTabs.length
}

export function clearClosedTabs() {
  closedTabs = []
  state.closedCount = 0
}

export const tabIdOf = (projectId, path) => `${projectId}:${path}`

// uid 是标签的稳定身份：id 跟着路径走，重命名会变；uid 不变，
// Monaco 的 model 才能在重命名后继续持有撤销栈与光标。
let tabSeq = 0
const nextUid = () => `tab-${++tabSeq}`

const findTab = (id) => state.tabs.find((tab) => tab.id === id) || null

const hasReadAccess = () => {
  const reason = sessionUnavailableReason('workspace-read')
  if (!reason) return true
  state.error = reason
  return false
}

const {
  clearAutosave,
  scheduleAutosave,
  saveTab,
  saveActive,
  saveAllDirty,
  revertTab,
  pollActiveFile,
} = createEditorSaver({ state, findTab, hasReadAccess })

export { saveTab, saveActive, saveAllDirty, revertTab, pollActiveFile }

// openFile 打开（或切到）一个文件；切换前先把当前脏标签存掉。
//
// pendingPosition 在恢复会话或搜索结果跳转时传入，已打开标签也会更新目标位置并递增 revealSeq。
export async function openFile({ projectId, path, pendingPosition = null }) {
  if (!hasReadAccess()) return
  const id = tabIdOf(projectId, path)
  const existing = findTab(id)
  if (existing) {
    if (pendingPosition) {
      existing.cursor = {
        line: pendingPosition.line || 1,
        column: pendingPosition.column || 1,
      }
      if (typeof pendingPosition.scrollTop === 'number') existing.scrollTop = pendingPosition.scrollTop
      existing.revealSeq = (existing.revealSeq || 0) + 1
    }
    return activateTab(id)
  }

  state.loading = true
  try {
    const { data, error } = await fetchFreshFile(projectId, path)
    if (!data) {
      state.error = error
      return
    }
    const current = findTab(state.activeId)
    if (current && current.dirty) await saveTab(current.id)

    const resolvedPath = data.path || path
    const tab = {
      id,
      uid: nextUid(),
      projectId,
      path: resolvedPath,
      language: languageForPath(resolvedPath),
      tabSize: INDENT_MODES[0].tabSize,
      insertSpaces: INDENT_MODES[0].insertSpaces,
      cursor: pendingPosition
        ? { line: pendingPosition.line, column: pendingPosition.column }
        : { line: 1, column: 1 },
      scrollTop: pendingPosition ? pendingPosition.scrollTop : 0,
      pendingPosition,
      revealSeq: 0,
    }
    applyDiskContent(tab, data)
    state.tabs = [...state.tabs, tab]
    state.activeId = id
    if (pendingPosition) state.cursor = { ...tab.cursor }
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

const resetStatusWhenNoTabs = () => {
  if (state.activeId !== '') return
  state.cursor = { line: 1, column: 1 }
  state.statusMessage = ''
}

// closeTab 关闭标签；脏标签先保存。默认压入关闭栈，供 Ctrl+Shift+T 恢复。
export async function closeTab(id, { recordClosed = true } = {}) {
  const tab = findTab(id)
  if (!tab) return
  clearAutosave(id)
  if (tab.dirty) await saveTab(id)
  if (recordClosed) pushClosedTab(tab)
  const index = state.tabs.findIndex((item) => item.id === id)
  const next = state.tabs.filter((item) => item.id !== id)
  state.tabs = next
  if (state.activeId === id) {
    const fallback = next[Math.min(index, next.length - 1)]
    state.activeId = fallback ? fallback.id : ''
  }
  resetStatusWhenNoTabs()
}

// moveTab 按目标下标重排标签位置（toIndex 为移动后在 tabs 中的最终下标）。
export function moveTab(fromId, toIndex) {
  const fromIndex = state.tabs.findIndex((item) => item.id === fromId)
  if (fromIndex < 0 || !Number.isFinite(toIndex)) return
  const clamped = Math.max(0, Math.min(state.tabs.length - 1, Math.round(toIndex)))
  if (fromIndex === clamped) return
  const next = [...state.tabs]
  const [moved] = next.splice(fromIndex, 1)
  next.splice(clamped, 0, moved)
  state.tabs = next
}

// reopenClosedTab 弹出关闭栈栈顶，重新打开对应标签并恢复关闭前位置。
export async function reopenClosedTab() {
  while (closedTabs.length > 0) {
    const item = closedTabs.pop()
    state.closedCount = closedTabs.length
    if (findTab(item.id)) {
      await activateTab(item.id)
      return true
    }
    await openFile({
      projectId: item.projectId,
      path: item.path,
      pendingPosition: {
        line: item.cursor.line,
        column: item.cursor.column,
        scrollTop: item.scrollTop,
      },
    })
    return Boolean(findTab(item.id))
  }
  return false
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

// retargetTabs 把 from 及其子目录下已打开的标签改到 to。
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

export async function closeAllTabs({ recordClosed = true } = {}) {
  for (const tab of [...state.tabs]) {
    await closeTab(tab.id, { recordClosed })
  }
  if (!recordClosed) clearClosedTabs()
}

export async function closeOtherTabs(id) {
  if (!findTab(id)) return
  for (const tab of [...state.tabs]) {
    if (tab.id !== id) await closeTab(tab.id, { recordClosed: true })
  }
  await activateTab(id)
}

export async function closeTabsAfter(id) {
  const index = state.tabs.findIndex((tab) => tab.id === id)
  if (index < 0) return
  for (const tab of state.tabs.slice(index + 1)) {
    await closeTab(tab.id, { recordClosed: true })
  }
}

export function closeTabsUnder(path) {
  if (!path) return
  const prefix = `${path}/`
  const matchesPath = (p) => p === path || p.startsWith(prefix)
  closedTabs = closedTabs.filter((item) => !matchesPath(item.path))
  state.closedCount = closedTabs.length
  const gone = state.tabs.filter((tab) => matchesPath(tab.path))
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

// setTabLanguage 仅在当前会话内覆盖单个标签的 Monaco 语言（不落盘、不标脏，关掉标签即失效）。
export function setTabLanguage(id, language) {
  const tab = findTab(id)
  if (!tab || !language) return
  tab.language = String(language)
}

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
  const tab = findTab(state.activeId)
  if (tab) tab.cursor = { line, column }
}

export function setScrollTop(scrollTop) {
  const tab = findTab(state.activeId)
  if (!tab) return
  tab.scrollTop = Math.max(0, Math.round(Number(scrollTop) || 0))
}

export function tabPosition(key) {
  const tab = state.tabs.find((item) => item.uid === key || item.id === key) || null
  if (!tab) return null
  const cursor = tab.cursor || { line: 1, column: 1 }
  return { line: cursor.line, column: cursor.column, scrollTop: tab.scrollTop || 0 }
}

export function setStatusMessage(message) {
  state.statusMessage = message
}

export const activeTab = computed(() => findTab(state.activeId))

export const uiEditor = readonly(state)
