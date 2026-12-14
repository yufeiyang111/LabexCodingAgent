// 菜单动作：每个菜单项 id 对应一个真实动作。
//
// 三类来源：
//   1. 状态层单例（useEditor / useDesktopState / useOpenFolder）；
//   2. 编辑器实例（workbenchBridge.editorHost）；
//   3. 工作台与外壳登记的回调（workbenchBridge.workbenchHost / appHost）。
// 没有实现能力的项不出现在 useMenuItems.js 里——不做点了没反应的菜单。
//
// Monaco 的 action id 都在 monaco-editor@0.58 里核对过：
// undo / redo / editor.action.selectAll / editor.action.clipboard{Cut,Copy,Paste}Action
// / actions.find / editor.action.startFindReplaceAction。
// editor.trigger 先查 action 再退回 command，两类 id 都能用。

import { nextTick, reactive, ref } from 'vue'
import { RELEASE_DOWNLOAD_URL } from '../constants.js'
import { toggleTheme } from './useDesktopState.js'
import { activeTab, closeTab, revertTab, saveActive, saveAllDirty } from './useEditor.js'
import {
  EDITOR_FONT_SIZE_STEP,
  resetEditorFontSize,
  stepEditorFontSize,
  toggleMinimap,
  toggleRenderWhitespace,
  toggleWordWrap,
  uiEditorPrefs,
} from './useEditorPrefs.js'
import { menuActionId } from './useMenuItems.js'
import { openFolderDialog } from './useOpenFolder.js'
import { resetZoom, zoomIn, zoomOut } from './uiZoom.js'
import { stepTab } from './useWorkbenchShortcuts.js'
import { appHost, editorHost, workbenchHost } from './workbenchBridge.js'

// 关于面板的开关：菜单栏在 App.vue 里，状态放在这里免得再开一条通道。
export const aboutOpen = ref(false)

// 确认弹窗状态：供需要二次确认的菜单动作（如丢弃未保存编辑的还原文件）使用。
export const confirmDialog = reactive({
  open: false,
  title: '',
  message: '',
  confirmLabel: '确认',
  danger: false,
  onConfirm: null,
})

export function askConfirm({ title, message, confirmLabel = '确认', danger = false, onConfirm }) {
  confirmDialog.title = title
  confirmDialog.message = message
  confirmDialog.confirmLabel = confirmLabel
  confirmDialog.danger = Boolean(danger)
  confirmDialog.onConfirm = typeof onConfirm === 'function' ? onConfirm : null
  confirmDialog.open = true
}

export function cancelConfirm() {
  confirmDialog.open = false
  confirmDialog.onConfirm = null
}

export function acceptConfirm() {
  const fn = confirmDialog.onConfirm
  cancelConfirm()
  if (fn) return fn()
}

const triggerEditor = (actionId) => {
  const host = editorHost.value
  if (!host) return false
  host.trigger('menu', actionId, null)
  return true
}

const callWorkbench = (name) => {
  const host = workbenchHost.value
  if (!host || typeof host[name] !== 'function') return false
  return host[name]() !== false
}

const callInWorkbench = async (name) => {
  if (workbenchHost.value && typeof workbenchHost.value[name] === 'function') {
    return workbenchHost.value[name]()
  }
  const app = appHost.value
  if (!app || typeof app.gotoPage !== 'function') return false
  app.gotoPage('workbench')
  await nextTick()
  if (workbenchHost.value && typeof workbenchHost.value[name] === 'function') {
    return workbenchHost.value[name]()
  }
  return false
}

const revertActiveFile = () => {
  const tab = activeTab.value
  if (!tab) return false
  if (!tab.dirty) return revertTab(tab.id)
  askConfirm({
    title: '还原文件',
    message: `确定放弃「${tab.path}」的未保存编辑并从磁盘重新读取？`,
    confirmLabel: '还原',
    danger: true,
    onConfirm: () => revertTab(tab.id),
  })
  return true
}

// MENU_ACTIONS 的键是 menuActionId(menuId, itemId)。
export const MENU_ACTIONS = {
  'file.newFile': () => callInWorkbench('newFile'),
  'file.newFolder': () => callInWorkbench('newFolder'),
  'file.openFolder': () => openFolderDialog(),
  'file.closeFolder': () => callWorkbench('closeWorkspace'),
  'file.save': () => saveActive(),
  'file.saveAll': () => saveAllDirty(),
  'file.revert': () => revertActiveFile(),
  'file.closeEditor': () => {
    const tab = activeTab.value
    if (tab) closeTab(tab.id)
  },
  'file.reopenEditor': () => callInWorkbench('reopenTab'),
  'edit.undo': () => triggerEditor('undo'),
  'edit.redo': () => triggerEditor('redo'),
  'edit.cut': () => triggerEditor('editor.action.clipboardCutAction'),
  'edit.copy': () => triggerEditor('editor.action.clipboardCopyAction'),
  'edit.paste': () => triggerEditor('editor.action.clipboardPasteAction'),
  'edit.find': () => triggerEditor('actions.find'),
  'edit.replace': () => triggerEditor('editor.action.startFindReplaceAction'),
  'selection.selectAll': () => triggerEditor('editor.action.selectAll'),
  'view.commandPalette': () => {
    if (appHost.value && typeof appHost.value.openCommandPalette === 'function') {
      appHost.value.openCommandPalette()
      return true
    }
    return false
  },
  'view.explorer': () => {
    if (callWorkbench('toggleSidebar')) return true
    if (appHost.value && typeof appHost.value.gotoPage === 'function') {
      appHost.value.gotoPage('workbench')
      return true
    }
    return false
  },
  'view.search': () => callInWorkbench('openSearch'),
  'view.theme': () => toggleTheme(),
  'view.zoomIn': () => zoomIn(),
  'view.zoomOut': () => zoomOut(),
  'view.zoomReset': () => resetZoom(),
  'view.wordWrap': () => toggleWordWrap(window.localStorage),
  'view.minimap': () => toggleMinimap(window.localStorage),
  'view.renderWhitespace': () => toggleRenderWhitespace(window.localStorage),
  'view.editorFontSizeUp': () => stepEditorFontSize(window.localStorage, EDITOR_FONT_SIZE_STEP),
  'view.editorFontSizeDown': () => stepEditorFontSize(window.localStorage, -EDITOR_FONT_SIZE_STEP),
  'view.editorFontSizeReset': () => resetEditorFontSize(window.localStorage),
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

export const MENU_ITEM_CHECKED = {
  'view.wordWrap': () => uiEditorPrefs.wordWrap === 'on',
  'view.minimap': () => Boolean(uiEditorPrefs.minimap),
  'view.renderWhitespace': () => uiEditorPrefs.renderWhitespace !== 'none',
}

export function isMenuItemChecked(menuId, itemId) {
  const fn = MENU_ITEM_CHECKED[menuActionId(menuId, itemId)]
  return typeof fn === 'function' ? Boolean(fn()) : false
}

// runMenuAction 执行一个动作；没有实现时返回 false。
export function runMenuAction(actionId) {
  const action = MENU_ACTIONS[actionId]
  if (!action) return false
  action()
  return true
}
