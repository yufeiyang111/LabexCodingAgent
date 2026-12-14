// 工作台三个右键/工具栏入口的接线：文件树菜单、标签菜单、资源管理器动作。
//
// 从 WorkbenchView 拆出来：三个 use* 的构造加各自的回调有六十多行，
// 主视图要守 400 行门禁。这里只做装配，状态仍然全部来自单例。
import { useExplorerActions } from './useExplorerActions.js'
import { useTabContextMenu } from './useTabContextMenu.js'
import { useTreeContextMenu } from './useTreeContextMenu.js'
import { closeTabsUnder, openFile, retargetTabs, setStatusMessage } from './useEditor.js'
import { askConfirm } from './useMenuActions.js'
import { movePath } from './useEditorIO.js'
import { sessionUnavailableReason } from './useSession.js'
import { collapseAll, dropNode, refreshExpanded, renameNode, toggleDir } from './useWorkspace.js'
import { basenameOf, joinPath } from './workspacePaths.js'

export function useWorkbenchMenus({
  getProjectId,
  getRootPath,
  getWorkspaceName,
  getFocusedRow,
  getSelectedPaths,
  getAnchor,
  sideEl,
  onFocusPath,
  onFocusEditor,
}) {
  const status = (message) => setStatusMessage(message)

  const treeMenu = useTreeContextMenu({
    getProjectId,
    getRootPath,
    getWorkspaceName,
    getSelectedPaths,
    onRenamed: (from, to) => {
      renameNode(from, to)
      retargetTabs(from, to)
      refreshExpanded()
      status(`已重命名为 ${to}`)
    },
    onError: status,
    onDeleted: (path, opts) => {
      dropNode(path)
      closeTabsUnder(path)
      if (!opts || !opts.silent) {
        refreshExpanded()
        status(`已删除 ${path}`)
      }
    },
    onBatchDeleted: async ({ deleted, failures }) => {
      await refreshExpanded()
      if (failures.length === 0) {
        status(`已删除 ${deleted.length} 个项目`)
        return
      }
      const detail = failures.map((f) => (f.path ? `${f.path}: ${f.message}` : f.message)).join('；')
      status(`已删除 ${deleted.length} 项，${failures.length} 项失败（${detail}）`)
    },
    onCreated: async (path, isDir) => {
      await refreshExpanded()
      if (isDir) {
        // 新建的文件夹直接展开并选中：下一次「新建文件」的默认目录就是它，
        // 用户不必先自己展开、再右键那一行。
        await toggleDir(path)
        if (onFocusPath) onFocusPath(path)
      } else {
        // 只有新建文件才打开：新建文件夹去打开它会得到后端的「path 不是文件」。
        await openFile({ projectId: getProjectId(), path })
        // 刚建的文件下一步一定是打字，把焦点交给编辑器；打开已有文件不这么做，
        // 否则会抢走文件树的键盘焦点。
        if (onFocusEditor) await onFocusEditor()
      }
      // openFile 成功会清掉 statusMessage，所以提示必须等它结束再写。
      status(isDir ? `已创建文件夹 ${path}` : `已创建 ${path}`)
    },
    onCopied: (text) => status(`已复制：${text}`),
    onRevealed: (path) =>
      status(path === '' ? '已在资源管理器中打开工作区根' : `已在资源管理器中显示 ${path}`),
  })

  const tabMenu = useTabContextMenu({
    getProjectId,
    getRootPath,
    getWorkspaceName,
    onStatus: status,
    onError: status,
  })

  const resolveAnchor = () => {
    if (getAnchor) return getAnchor()
    const el = sideEl && sideEl.value
    if (!el) return { x: 12, y: 96 }
    const rect = el.getBoundingClientRect()
    return { x: rect.left, y: rect.top + 84 }
  }

  const explorer = useExplorerActions({
    getProjectId,
    getFocusedRow,
    getAnchor: resolveAnchor,
    menu: treeMenu,
    onStatus: status,
    onError: status,
  })

  // 工具栏与树菜单的「折叠全部」走同一个函数。
  const collapseAllDirs = () => {
    collapseAll()
    status('已折叠全部目录')
  }

  // executeMove 经用户二次确认后真正发起 POST /api/workspace/move 并同步更新树节点与打开标签。
  const executeMove = async (projectId, { from, to }) => {
    try {
      const { resp, data, message } = await movePath({ projectId, from, to })
      if (!resp.ok) {
        status(message || `移动失败（HTTP ${resp.status}）`)
        return false
      }
      const nextPath = (data && data.path) || joinPath(to, basenameOf(from))
      renameNode(from, nextPath)
      retargetTabs(from, nextPath)
      await refreshExpanded()
      status(`已移动到 ${nextPath}`)
      return true
    } catch (err) {
      status(`移动失败：${err.message}`)
      return false
    }
  }

  // moveInTree 处理文件树拖拽移动：弹窗二次确认后才真正执行，避免误拖直接修改磁盘目录。
  const moveInTree = ({ from, to }) => {
    const reason = sessionUnavailableReason('workspace-write')
    if (reason) {
      status(reason)
      return false
    }
    const projectId = getProjectId()
    if (projectId === null) {
      status('尚未选中项目')
      return false
    }
    if (!from || from === to) return false
    const destLabel = to || '工作区根目录'
    askConfirm({
      title: '确认移动',
      message: `确定将「${from}」移动到「${destLabel}」？`,
      confirmLabel: '确认移动',
      onConfirm: () => executeMove(projectId, { from, to }),
    })
    return true
  }

  return {
    treeMenu,
    tabMenu,
    explorer,
    collapseAllDirs,
    moveInTree,
    onTreeContextMenu: (event, row) => treeMenu.openAt(event, row),
    onTabContextMenu: (event, tab) => tabMenu.openAt(event, tab),
  }
}
