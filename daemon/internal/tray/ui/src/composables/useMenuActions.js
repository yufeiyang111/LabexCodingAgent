// 菜单动作：每个菜单项 id 对应一个真实动作。
//
// 三类来源：
//   1. 状态层单例（useEditor / useDesktopState / useOpenFolder）；
//   2. 编辑器实例（workbenchBridge.editorHost）；
//   3. 工作台页登记的回调（workbenchBridge.workbenchHost）。
// 没有实现能力的项不出现在 useMenuItems.js 里——不做点了没反应的菜单。
//
// Monaco 的 action id 都在 monaco-editor@0.58 里核对过：
// undo / redo / editor.action.selectAll / editor.action.clipboard{Cut,Copy,Paste}Action
// / actions.find / editor.action.startFindReplaceAction。
// editor.trigger 先查 action 再退回 command，两类 id 都能用。

import { ref } from 'vue'
import { RELEASE_DOWNLOAD_URL } from '../constants.js'
import { toggleTheme } from './useDesktopState.js'
import { activeTab, closeTab, saveActive } from './useEditor.js'
import { openFolderDialog } from './useOpenFolder.js'
import { resetZoom, zoomIn, zoomOut } from './uiZoom.js'
import { stepTab } from './useWorkbenchShortcuts.js'
import { editorHost, workbenchHost } from './workbenchBridge.js'

// 关于面板的开关：菜单栏在 App.vue 里，状态放在这里免得再开一条通道。
export const aboutOpen = ref(false)

const triggerEditor = (actionId) => {
  const host = editorHost.value
  if (!host) return false
  host.trigger('menu', actionId, null)
  return true
}

const callWorkbench = (name) => {
  const host = workbenchHost.value
  if (!host || typeof host[name] !== 'function') return false
  host[name]()
  return true
}

// MENU_ACTIONS 的键是 menuActionId(menuId, itemId)。
export const MENU_ACTIONS = {
  'file.openFolder': () => openFolderDialog(),
  'file.closeFolder': () => callWorkbench('closeWorkspace'),
  'file.save': () => saveActive(),
  'file.closeEditor': () => {
    const tab = activeTab.value
    if (tab) closeTab(tab.id)
  },
  'edit.undo': () => triggerEditor('undo'),
  'edit.redo': () => triggerEditor('redo'),
  'edit.cut': () => triggerEditor('editor.action.clipboardCutAction'),
  'edit.copy': () => triggerEditor('editor.action.clipboardCopyAction'),
  'edit.paste': () => triggerEditor('editor.action.clipboardPasteAction'),
  'edit.find': () => triggerEditor('actions.find'),
  'edit.replace': () => triggerEditor('editor.action.startFindReplaceAction'),
  'selection.selectAll': () => triggerEditor('editor.action.selectAll'),
  'view.explorer': () => callWorkbench('toggleSidebar'),
  'view.theme': () => toggleTheme(),
  'view.zoomIn': () => zoomIn(),
  'view.zoomOut': () => zoomOut(),
  'view.zoomReset': () => resetZoom(),
  'goto.gotoFile': () => callWorkbench('quickOpen'),
  'goto.gotoLine': () => callWorkbench('gotoLine'),
  'goto.nextTab': () => stepTab(1),
  'goto.prevTab': () => stepTab(-1),
  'help.about': () => {
    aboutOpen.value = true
  },
  // 菜单点击是用户手势，window.open 会触发 WebView2 的 NewWindowRequested，
  // 宿主（cmd/labex-gui 的 onNewWindowRequested）用系统浏览器打开外链。
  'help.download': () => window.open(RELEASE_DOWNLOAD_URL, '_blank'),
}

// runMenuAction 执行一个动作；没有实现时返回 false。
export function runMenuAction(actionId) {
  const action = MENU_ACTIONS[actionId]
  if (!action) return false
  action()
  return true
}
