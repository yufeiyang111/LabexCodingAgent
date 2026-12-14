// 文件树右键菜单：状态与动作分发。
//
// 动作全部走 useEditorIO 的接口（新建文件复用 POST /api/workspace/file 的
// create=true），这里不自己拼请求。删除用就地确认条而不是 window.confirm：
// WebView2 里的原生确认框很丑，而且会阻塞事件循环。
//
// 目标是根目录时带 isRoot：重命名与删除对根没有意义（rename 会把 '' 改成别的路径），
// 菜单项直接不渲染，不灰掉——本项目不做点了没反应的按钮。

import { reactive } from 'vue'
import { askConfirm } from './useMenuActions.js'
import { sessionUnavailableReason } from './useSession.js'
import { deletePath, makeDir, renamePath, revealPath, writeFile } from './useEditorIO.js'
import { sortPathsForDelete } from './useTreeSelection.js'
import { currentZoom } from './uiZoom.js'
import { copyTextFor, joinPath, parentPathOf } from './workspacePaths.js'

export { joinPath, parentPathOf }

// COPY_MODES 是三种复制动作的展示名；顺序就是菜单里的顺序，中间不加分隔线。
export const COPY_MODES = [
  { mode: 'relative', label: '复制相对路径' },
  { mode: 'absolute', label: '复制绝对路径' },
  { mode: 'name', label: '复制文件名' },
]

export function useTreeContextMenu({
  getProjectId,
  getRootPath,
  getWorkspaceName,
  getSelectedPaths,
  onRenamed,
  onDeleted,
  onBatchDeleted,
  onCreated,
  onCopied,
  onRevealed,
  onError,
}) {
  const state = reactive({
    open: false,
    x: 0,
    y: 0,
    // { path, name, isDir, isRoot }
    target: null,
    selectedCount: 0,
    // '' | 'newFile' | 'newFolder' | 'rename' | 'delete'
    mode: '',
    draft: '',
    error: '',
    pending: false,
  })

  const close = () => {
    state.open = false
    state.mode = ''
    state.draft = ''
    state.error = ''
    state.pending = false
  }

  // openAt 打开菜单；row 为空表示右键落在树的空白处，目标是工作区根。
  const openAt = (event, row) => {
    event.preventDefault()
    // 菜单是 fixed 定位：根元素有 CSS zoom 时 left/top 会被放大，坐标先除以 zoom。
    const zoom = currentZoom()
    state.open = true
    state.x = event.clientX / zoom
    state.y = event.clientY / zoom
    state.target = row
      ? { path: row.path, name: row.name, isDir: Boolean(row.isDir), isRoot: false }
      : { path: '', name: String(getWorkspaceName ? getWorkspaceName() || '' : ''), isDir: true, isRoot: true }
    const selected = row && getSelectedPaths ? getSelectedPaths() : []
    state.selectedCount = row && selected.includes(row.path) ? selected.length : 0
    state.mode = ''
    state.draft = ''
    state.error = ''
    state.pending = false
  }

  const runBatchDelete = async (targets) => {
    const reason = sessionUnavailableReason('workspace-write')
    if (reason) {
      if (onBatchDeleted) onBatchDeleted({ deleted: [], failures: [{ path: '', message: reason }] })
      return
    }
    const projectId = getProjectId()
    if (projectId === null) return
    const ordered = sortPathsForDelete(targets)
    const deleted = []
    const failures = []
    for (const path of ordered) {
      try {
        const { resp, message } = await deletePath({ projectId, path })
        if (resp.ok) {
          deleted.push(path)
          if (onDeleted) onDeleted(path, { silent: true })
        } else {
          failures.push({ path, message: message || `HTTP ${resp.status}` })
        }
      } catch (err) {
        failures.push({ path, message: err.message })
      }
    }
    if (onBatchDeleted) await onBatchDeleted({ deleted, failures })
  }

  const notifyError = (message) => {
    if (onError) onError(message)
  }

  const executeRename = async (projectId, target, to) => {
    const reason = sessionUnavailableReason('workspace-write')
    if (reason) return notifyError(reason)
    try {
      const { resp, message } = await renamePath({ projectId, from: target.path, to })
      if (!resp.ok) {
        notifyError(message || `重命名失败（HTTP ${resp.status}）`)
        return false
      }
      if (onRenamed) onRenamed(target.path, to)
      return true
    } catch (err) {
      notifyError(`重命名失败：${err.message}`)
      return false
    }
  }

  const executeSingleDelete = async (projectId, target, { silentError = false } = {}) => {
    const reason = sessionUnavailableReason('workspace-write')
    if (reason) {
      if (!silentError) notifyError(reason)
      return { ok: false, message: reason }
    }
    try {
      const { resp, message } = await deletePath({ projectId, path: target.path })
      if (!resp.ok) {
        const msg = message || `删除失败（HTTP ${resp.status}）`
        if (!silentError) notifyError(msg)
        return { ok: false, message: msg }
      }
      if (onDeleted) onDeleted(target.path)
      return { ok: true, message: '' }
    } catch (err) {
      const msg = `删除失败：${err.message}`
      if (!silentError) notifyError(msg)
      return { ok: false, message: msg }
    }
  }

  const startMode = (mode) => {
    if (mode === 'delete' && state.target && !state.target.isRoot) {
      const selected = getSelectedPaths ? getSelectedPaths() : []
      if (selected.length > 1 && selected.includes(state.target.path)) {
        const snapshot = [...selected]
        close()
        askConfirm({
          title: '批量删除',
          message: `确定删除选中的 ${snapshot.length} 个项目？非空目录将保留并汇总失败项。`,
          confirmLabel: '删除',
          danger: true,
          onConfirm: () => runBatchDelete(snapshot),
        })
        return
      }
      const targetSnapshot = { ...state.target }
      const projectId = getProjectId()
      if (projectId === null) {
        fail('尚未选中项目')
        return
      }
      close()
      askConfirm({
        title: '确认删除',
        message: `确定删除「${targetSnapshot.path}」？此操作不可撤销。`,
        confirmLabel: '删除',
        danger: true,
        onConfirm: () => executeSingleDelete(projectId, targetSnapshot),
      })
      return
    }
    state.mode = mode
    state.error = ''
    state.draft = mode === 'rename' && state.target ? state.target.name : ''
  }

  const cancel = () => {
    state.mode = ''
    state.draft = ''
    state.error = ''
  }

  const fail = (message) => {
    state.error = message
    state.pending = false
  }

  // copyPath 纯前端：把三种形式的路径写进剪贴板。
  //
  // WebView2 里 navigator.clipboard 在非用户手势下会 reject，失败如实报到 state.error。
  const copyPath = async (mode) => {
    if (!state.target) return
    const text = copyTextFor(mode, {
      path: state.target.path,
      rootPath: getRootPath ? getRootPath() : '',
      workspaceName: state.target.isRoot ? state.target.name : '',
    })
    try {
      await navigator.clipboard.writeText(text)
      if (onCopied) onCopied(text)
      close()
    } catch (err) {
      fail(`复制失败：${err.message}`)
    }
  }

  // revealTarget 在系统文件管理器里打开目标；根目录打开工作区根本身。
  const revealTarget = async () => {
    const target = state.target
    if (!target || state.pending) return
    const reason = sessionUnavailableReason('workspace-read')
    if (reason) return fail(reason)
    const projectId = getProjectId()
    if (projectId === null) return fail('尚未选中项目')

    state.pending = true
    state.error = ''
    try {
      const { resp, message } = await revealPath({ projectId, path: target.path })
      if (!resp.ok) return fail(message)
      if (onRevealed) onRevealed(target.path)
      close()
    } catch (err) {
      fail(`打开资源管理器失败：${err.message}`)
    }
  }

  const submit = async () => {
    const target = state.target
    if (!target || state.pending) return
    const reason = sessionUnavailableReason('workspace-write')
    if (reason) {
      fail(reason)
      return
    }
    const projectId = getProjectId()
    if (projectId === null) {
      fail('尚未选中项目')
      return
    }
    const draft = state.draft.trim()
    if (state.mode !== 'delete' && draft === '') {
      fail('名称不能为空')
      return
    }

    state.pending = true
    state.error = ''
    try {
      if (state.mode === 'newFile') {
        // 新建在目标所在目录里：点是目录就进目录，点是文件就进它的父目录。
        const dir = target.isDir ? target.path : parentPathOf(target.path)
        const path = joinPath(dir, draft)
        const { resp, message } = await writeFile({ projectId, path, content: '', create: true })
        if (!resp.ok) return fail(message)
        if (onCreated) onCreated(path, false)
      } else if (state.mode === 'newFolder') {
        const dir = target.isDir ? target.path : parentPathOf(target.path)
        const path = joinPath(dir, draft)
        const { resp, message } = await makeDir({ projectId, path })
        if (!resp.ok) return fail(message)
        if (onCreated) onCreated(path, true)
      } else if (state.mode === 'rename') {
        const to = joinPath(parentPathOf(target.path), draft)
        if (to === target.path) {
          close()
          return
        }
        const targetSnapshot = { ...target }
        close()
        askConfirm({
          title: '确认重命名',
          message: `确定将「${targetSnapshot.path}」重命名为「${to}」？`,
          confirmLabel: '确认重命名',
          onConfirm: () => executeRename(projectId, targetSnapshot, to),
        })
        return
      } else if (state.mode === 'delete') {
        const res = await executeSingleDelete(projectId, target, { silentError: true })
        if (!res.ok) return fail(res.message)
      } else {
        state.pending = false
        return
      }
      close()
    } catch (err) {
      fail(`操作失败：${err.message}`)
    }
  }

  return { state, openAt, close, startMode, cancel, copyPath, revealTarget, submit }
}
