// 标签右键菜单：关闭 / 关闭其他 / 关闭右侧 / 关闭全部 / 复制路径 / 在资源管理器中显示。
//
// 关闭类动作全部走 useEditor 的单例函数（脏标签照旧先保存），复制与 reveal 走
// workspacePaths + useEditorIO——与文件树右键菜单是同一套实现，不复制代码。
//
// 「关闭其他」在只剩一个标签时不可用；「关闭右侧」在当前是最后一个时不渲染。

import { reactive } from 'vue'
import { sessionUnavailableReason } from './useSession.js'
import { revealPath } from './useEditorIO.js'
import { closeAllTabs, closeOtherTabs, closeTab, closeTabsAfter, uiEditor } from './useEditor.js'
import { currentZoom } from './uiZoom.js'
import { copyTextFor } from './workspacePaths.js'

export function useTabContextMenu({ getProjectId, getRootPath, getWorkspaceName, onStatus, onError }) {
  const state = reactive({
    open: false,
    x: 0,
    y: 0,
    // { id, path }
    target: null,
    error: '',
  })

  const status = (message) => {
    if (onStatus) onStatus(message)
  }
  const fail = (message) => {
    if (onError) onError(message)
    state.error = message
  }

  const close = () => {
    state.open = false
    state.error = ''
  }

  const tabIndex = (id) => uiEditor.tabs.findIndex((tab) => tab.id === id)

  const openAt = (event, tab) => {
    event.preventDefault()
    event.stopPropagation()
    const zoom = currentZoom()
    state.open = true
    state.x = event.clientX / zoom
    state.y = event.clientY / zoom
    state.target = { id: tab.id, path: tab.path }
    state.error = ''
  }

  // canCloseOthers / canCloseRight 给视图判断菜单项是否渲染。
  const canCloseOthers = () => uiEditor.tabs.length > 1
  const canCloseRight = () => {
    if (!state.target) return false
    const index = tabIndex(state.target.id)
    return index >= 0 && index < uiEditor.tabs.length - 1
  }

  const runClose = async () => {
    if (!state.target) return
    const id = state.target.id
    close()
    await closeTab(id)
  }

  const runCloseOthers = async () => {
    if (!state.target) return
    const id = state.target.id
    close()
    await closeOtherTabs(id)
    status('已关闭其他标签')
  }

  const runCloseRight = async () => {
    if (!state.target) return
    const id = state.target.id
    close()
    await closeTabsAfter(id)
    status('已关闭右侧标签')
  }

  const runCloseAll = async () => {
    close()
    await closeAllTabs()
  }

  // copyPath 与树菜单的「复制相对路径」是同一份实现（copyTextFor('relative')）。
  const copyPath = async () => {
    if (!state.target) return
    const text = copyTextFor('relative', {
      path: state.target.path,
      rootPath: getRootPath ? getRootPath() : '',
      workspaceName: getWorkspaceName ? getWorkspaceName() : '',
    })
    try {
      await navigator.clipboard.writeText(text)
      status(`已复制路径：${text}`)
      close()
    } catch (err) {
      fail(`复制失败：${err.message}`)
    }
  }

  const reveal = async () => {
    if (!state.target) return
    const reason = sessionUnavailableReason('workspace-read')
    if (reason) return fail(reason)
    const projectId = getProjectId()
    if (projectId === null) return fail('尚未选中项目')
    const path = state.target.path
    try {
      const { resp, message } = await revealPath({ projectId, path })
      if (!resp.ok) return fail(message)
      status(`已在资源管理器中显示 ${path}`)
      close()
    } catch (err) {
      fail(`打开资源管理器失败：${err.message}`)
    }
  }

  return {
    state,
    openAt,
    close,
    canCloseOthers,
    canCloseRight,
    runClose,
    runCloseOthers,
    runCloseRight,
    runCloseAll,
    copyPath,
    reveal,
  }
}
