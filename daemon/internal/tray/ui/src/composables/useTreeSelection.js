// 文件树多选状态：单选、Ctrl+点击切换、Shift+点击区间、以及按删除顺序（深→浅）排序。
//
// 多选集合以相对路径 path 为键；与树缓存的 dropNode / renameNode、工作区切换同步清理或改写。

import { reactive, readonly } from 'vue'

const state = reactive({
  // path -> true
  paths: {},
  anchor: '',
})

export const isPathSelected = (path) => Boolean(path && state.paths[path])

export const selectedCount = () => Object.keys(state.paths).length

export function selectedPaths(rows = null) {
  const keys = Object.keys(state.paths)
  if (keys.length === 0) return []
  if (!Array.isArray(rows) || rows.length === 0) return keys
  const ordered = []
  const seen = new Set()
  for (const row of rows) {
    if (!row || row.kind === 'more' || !row.path) continue
    if (state.paths[row.path] && !seen.has(row.path)) {
      seen.add(row.path)
      ordered.push(row.path)
    }
  }
  for (const k of keys) {
    if (!seen.has(k)) ordered.push(k)
  }
  return ordered
}

export function clearSelection() {
  state.paths = {}
  state.anchor = ''
}

export function selectSingle(path) {
  if (!path) {
    clearSelection()
    return
  }
  state.paths = { [path]: true }
  state.anchor = path
}

export function toggleSelect(path) {
  if (!path) return
  const next = { ...state.paths }
  if (next[path]) {
    delete next[path]
    if (state.anchor === path) {
      const remaining = Object.keys(next)
      state.anchor = remaining.length > 0 ? remaining[remaining.length - 1] : ''
    }
  } else {
    next[path] = true
    state.anchor = path
  }
  state.paths = next
}

export function selectRange(targetPath, rows) {
  if (!targetPath) return
  const list = (Array.isArray(rows) ? rows : []).filter((r) => r && r.kind !== 'more' && r.path)
  const targetIdx = list.findIndex((r) => r.path === targetPath)
  if (targetIdx < 0) {
    selectSingle(targetPath)
    return
  }
  const anchorIdx = state.anchor ? list.findIndex((r) => r.path === state.anchor) : -1
  if (anchorIdx < 0) {
    selectSingle(targetPath)
    return
  }
  const start = Math.min(anchorIdx, targetIdx)
  const end = Math.max(anchorIdx, targetIdx)
  const next = {}
  for (let i = start; i <= end; i += 1) {
    next[list[i].path] = true
  }
  state.paths = next
}

export function dropSelected(path) {
  if (!path) return
  const prefix = `${path}/`
  const gone = (p) => p === path || p.startsWith(prefix)
  const next = {}
  for (const key of Object.keys(state.paths)) {
    if (!gone(key)) next[key] = true
  }
  state.paths = next
  if (gone(state.anchor)) state.anchor = ''
}

export function renameSelected(from, to) {
  if (!from || !to || from === to) return
  const prefix = `${from}/`
  const remap = (p) => {
    if (p === from) return to
    if (p.startsWith(prefix)) return `${to}${p.slice(from.length)}`
    return p
  }
  const next = {}
  for (const key of Object.keys(state.paths)) {
    next[remap(key)] = true
  }
  state.paths = next
  if (state.anchor) state.anchor = remap(state.anchor)
}

// sortPathsForDelete 按目录深度从深到浅排序，保证同时选中目录与子文件时先删子项。
export function sortPathsForDelete(paths) {
  return [...new Set((paths || []).filter(Boolean))].sort((a, b) => {
    const depthDiff = b.split('/').length - a.split('/').length
    if (depthDiff !== 0) return depthDiff
    return a.localeCompare(b)
  })
}

export const uiTreeSelection = readonly(state)
