// 工作台会话的落盘与恢复：上次打开的工作区、标签、激活标签、每个标签的光标与滚动位置、
// 文件树的展开集合。
//
// 只存在本机 localStorage：这是窗口偏好，不是同步事实源。页面 Origin 由 daemon 的
// 固定端口保证稳定，否则换个端口就换一个存储域，什么也读不回来。
//
// 不恢复未保存的编辑内容：本项目的保存策略是「停止输入 1.5 秒自动存 + 失焦即存 +
// 关窗口刷一次」，正常路径下磁盘已经是最新内容；把缓冲区里的脏文本再恢复一遍，
// 会造出「磁盘与界面不一致」的第二套事实，比不恢复更糟。
//
// 恢复顺序固定：工作区 → 展开目录 → 标签（按原顺序）→ 激活标签 → 光标。
// 标签必须等工作区选中之后再开：openFile 带 projectId，开在工作区之前会 404。

import { activateTab, closeAllTabs, openFile, uiEditor } from './useEditor.js'
import { restoreExpanded, uiWorkspace } from './useWorkspace.js'

export const SESSION_KEY = 'labex-workbench-session'
// 光标每动一次都写一遍没有意义；500ms 足够把一次连续输入合并成一次写盘。
export const SESSION_SAVE_DELAY_MS = 500

const MAX_TABS = 40

const toInt = (value, fallback) => {
  const num = Number(value)
  return Number.isFinite(num) ? Math.round(num) : fallback
}

// normalizeTab 把一条落盘记录夹成可用的形状；path 是唯一必需字段。
const normalizeTab = (raw) => {
  if (!raw || typeof raw !== 'object') return null
  const path = typeof raw.path === 'string' ? raw.path.trim() : ''
  if (!path) return null
  return {
    path,
    line: Math.max(1, toInt(raw.line, 1)),
    column: Math.max(1, toInt(raw.column, 1)),
    scrollTop: Math.max(0, toInt(raw.scrollTop, 0)),
  }
}

// parseSession 读一条会话记录；坏 JSON 与旧结构一律当「没有记录」，不报错。
export function parseSession(text) {
  if (!text) return null
  let raw
  try {
    raw = JSON.parse(text)
  } catch (_) {
    return null
  }
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null
  const tabs = Array.isArray(raw.tabs)
    ? raw.tabs.map(normalizeTab).filter(Boolean).slice(0, MAX_TABS)
    : []
  const expanded = Array.isArray(raw.expanded)
    ? raw.expanded.filter((item) => typeof item === 'string' && item.trim() !== '')
    : []
  return {
    workspaceId: typeof raw.workspaceId === 'string' ? raw.workspaceId : '',
    tabs,
    activePath: typeof raw.activePath === 'string' ? raw.activePath : '',
    expanded,
  }
}

export const readSession = (storage) => {
  try {
    return parseSession(storage.getItem(SESSION_KEY))
  } catch (_) {
    return null
  }
}

export const writeSession = (storage, session) => {
  try {
    storage.setItem(SESSION_KEY, JSON.stringify(session))
  } catch (_) {
    // 存不进去只是下次恢复不了，不影响当前使用。
  }
}

// captureSession 从当前状态生成一份落盘记录。
export function captureSession(workspaceId) {
  return {
    workspaceId: workspaceId === null || workspaceId === undefined ? '' : String(workspaceId),
    tabs: uiEditor.tabs.map((tab) => ({
      path: tab.path,
      line: tab.cursor ? tab.cursor.line : 1,
      column: tab.cursor ? tab.cursor.column : 1,
      scrollTop: tab.scrollTop || 0,
    })),
    activePath: (uiEditor.tabs.find((tab) => tab.id === uiEditor.activeId) || {}).path || '',
    expanded: Object.keys(uiWorkspace.expanded),
  }
}

let saveTimer = null

// scheduleSave 合并高频改动（光标、滚动、输入）后再落盘一次。
export function scheduleSave(getWorkspaceId) {
  if (saveTimer !== null) clearTimeout(saveTimer)
  saveTimer = setTimeout(() => {
    saveTimer = null
    flushSave(getWorkspaceId)
  }, SESSION_SAVE_DELAY_MS)
}

export function flushSave(getWorkspaceId) {
  if (saveTimer !== null) {
    clearTimeout(saveTimer)
    saveTimer = null
  }
  const workspaceId = typeof getWorkspaceId === 'function' ? getWorkspaceId() : getWorkspaceId
  if (workspaceId === null || workspaceId === undefined || workspaceId === '') return
  writeSession(window.localStorage, captureSession(workspaceId))
}

export function cancelPendingSave() {
  if (saveTimer !== null) {
    clearTimeout(saveTimer)
    saveTimer = null
  }
}

// restoreSession 按落盘记录恢复标签与展开目录；返回是否真的恢复了东西。
//
// 记录里的 workspaceId 与当前工作区不一致时整条丢弃：那是另一个工作区的标签，
// 用当前 projectId 打开只会得到一串 404。
export async function restoreSession(projectId, session) {
  if (!session || projectId === null || projectId === undefined) return false
  const current = String(projectId)
  if (session.workspaceId !== current) return false
  if (session.tabs.length === 0 && session.expanded.length === 0) return false

  // 先清掉可能残留的标签（切换工作区时会走 clearWorkspace，但恢复路径上保险起见）。
  await closeAllTabs({ recordClosed: false })
  await restoreExpanded(session.expanded)

  for (const item of session.tabs) {
    await openFile({
      projectId,
      path: item.path,
      pendingPosition: { line: item.line, column: item.column, scrollTop: item.scrollTop },
    })
  }

  const target = session.tabs.find((item) => item.path === session.activePath)
  if (target) {
    await activateTab(`${projectId}:${target.path}`)
  }
  return true
}
