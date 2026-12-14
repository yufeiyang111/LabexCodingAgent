// 资源管理器工具栏与右键菜单共用的动作：新建、刷新、折叠全部、在资源管理器中显示。
//
// 「新建」不新开对话框：它把右键菜单切到 newFile / newFolder 模式，由菜单自己
// 渲染内联输入行——两条入口共用同一份实现，用户看到的也是同一套交互。
//
// 新建落在哪个目录：焦点行是目录就用它，是文件就用它的父目录，没有焦点行就用根。

import { sessionUnavailableReason } from './useSession.js'
import { revealPath } from './useEditorIO.js'
import { parentPathOf } from './workspacePaths.js'
import { collapseAll, loadDir, refreshExpanded } from './useWorkspace.js'

// createDirFor 是「在当前选中目录下新建」的目录判定，纯函数便于单测。
export const createDirFor = (focusedRow) => {
  if (!focusedRow) return ''
  if (focusedRow.isDir) return String(focusedRow.path || '')
  return parentPathOf(focusedRow.path)
}

export function useExplorerActions({
  getProjectId,
  getFocusedRow,
  getAnchor,
  menu,
  onStatus,
  onError,
}) {
  const status = (message) => {
    if (onStatus) onStatus(message)
  }
  const fail = (message) => {
    if (onError) onError(message)
  }

  // startCreate 让右键菜单在目标目录上进入新建模式。
  //
  // 菜单的 target 决定「新建到哪个目录」：这里先把它设成选中目录，
  // 再交给 menu.startMode，内联输入行与提交逻辑都不用改。
  //
  // 菜单本体只在 state.open 为真时渲染，所以这里必须把 open 打开并给一个位置：
  // 工具栏按钮没有鼠标坐标，位置由调用方给（默认贴在侧栏顶部工具栏下方）。
  const startCreate = (mode) => {
    const reason = sessionUnavailableReason('workspace-write')
    if (reason) {
      fail(reason)
      return false
    }
    const projectId = getProjectId()
    if (projectId === null) {
      fail('请先打开文件夹')
      return false
    }
    const dir = createDirFor(getFocusedRow ? getFocusedRow() : null)
    const anchor = (getAnchor && getAnchor()) || { x: 12, y: 96 }
    menu.state.open = true
    menu.state.x = anchor.x
    menu.state.y = anchor.y
    menu.state.target = {
      path: dir,
      name: dir === '' ? '' : dir.split('/').pop(),
      isDir: true,
      isRoot: dir === '',
    }
    menu.state.error = ''
    menu.startMode(mode)
    return true
  }

  const startNewFile = () => startCreate('newFile')
  const startNewFolder = () => startCreate('newFolder')

  // refresh 先重拉已展开目录，再单独拉一次根目录第一页。
  //
  // 根目录的条目数是轮询按 keepCount 决定的，用户刚在外部删了文件时它可能只缩不增；
  // 显式刷新要看到「外部新建的文件」，所以根目录固定从第一页重拉。
  const refresh = async () => {
    await refreshExpanded()
    await loadDir('')
    status('已刷新资源管理器')
  }

  const collapse = () => {
    collapseAll()
    status('已折叠全部目录')
  }

  const reveal = async (path) => {
    const reason = sessionUnavailableReason('workspace-read')
    if (reason) {
      fail(reason)
      return
    }
    const projectId = getProjectId()
    if (projectId === null) {
      fail('尚未选中项目')
      return
    }
    const { resp, message } = await revealPath({ projectId, path })
    if (!resp.ok) {
      fail(message)
      return
    }
    status(path === '' ? '已在资源管理器中打开工作区根' : `已在资源管理器中显示 ${path}`)
  }

  return { startNewFile, startNewFolder, refresh, collapse, reveal }
}
