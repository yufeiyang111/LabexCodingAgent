// 工作台全局快捷键与标签导航。
//
// Ctrl+N / Ctrl+Shift+N / Ctrl+W / Ctrl+Tab / Ctrl+Shift+Tab / Ctrl+B / Ctrl+1..9 / Ctrl+P / Escape。
// Ctrl+S 不在这里：MonacoHost 已经挂了编辑器命令与全局监听，重复实现会双发。
//
// Escape 只在焦点在编辑器里时把焦点交回文件树；在输入框里按 Escape 由输入框自己处理。

import { activateTab, activeTab, closeTab, uiEditor } from './useEditor.js'

// 标签导航只依赖 useEditor 这个单例，所以放在模块级导出：
// 菜单栏的「下一个 / 上一个标签」与快捷键必须走同一份实现。
export const stepTab = (delta) => {
  const tabs = uiEditor.tabs
  if (tabs.length === 0) return
  const index = tabs.findIndex((tab) => tab.id === uiEditor.activeId)
  const next = tabs[(index + delta + tabs.length) % tabs.length]
  if (next) activateTab(next.id)
}

export const activateIndex = (index) => {
  const tab = uiEditor.tabs[index]
  if (tab) activateTab(tab.id)
}

export const closeActiveTab = () => {
  if (activeTab.value) closeTab(activeTab.value.id)
}

export function useWorkbenchShortcuts({
  onToggleSidebar,
  onSearch,
  onQuickOpen,
  onNewFile,
  onNewFolder,
  onReopenTab,
  onEscape,
}) {
  const onKeydown = (event) => {
    if (event.key === 'Escape') {
      if (onEscape && onEscape()) event.preventDefault()
      return
    }
    if (!(event.ctrlKey || event.metaKey) || event.altKey) return
    const key = String(event.key || '').toLowerCase()

    if (key === 'f' && event.shiftKey) {
      event.preventDefault()
      if (onSearch) onSearch()
      return
    }

    if (key === 'n') {
      event.preventDefault()
      if (event.shiftKey) {
        if (onNewFolder) onNewFolder()
      } else if (onNewFile) {
        onNewFile()
      }
      return
    }
    if (key === 'w' && !event.shiftKey) {
      event.preventDefault()
      closeActiveTab()
      return
    }
    if (key === 't' && event.shiftKey) {
      event.preventDefault()
      if (onReopenTab) onReopenTab()
      return
    }
    if (key === 'b' && !event.shiftKey) {
      event.preventDefault()
      if (onToggleSidebar) onToggleSidebar()
      return
    }
    if (key === 'p' && !event.shiftKey) {
      event.preventDefault()
      if (onQuickOpen) onQuickOpen()
      return
    }
    if (key === 'tab') {
      event.preventDefault()
      stepTab(event.shiftKey ? -1 : 1)
      return
    }
    if (/^[1-9]$/.test(key) && !event.shiftKey) {
      event.preventDefault()
      activateIndex(Number(key) - 1)
    }
  }

  return { onKeydown, stepTab, activateIndex, closeActiveTab }
}
