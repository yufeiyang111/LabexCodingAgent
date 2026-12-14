// 工作台 Side Bar 面板切换（「资源管理器」与「搜索」），切换状态持久化到 localStorage。
//
// 参照 useActivityBar.js：落盘逻辑全部留在 composable 内，Vue 模板不直接访问 window。

import { ref } from 'vue'

export const SIDEBAR_PANEL_KEY = 'labex-workbench-sidebar-panel'
export const PANEL_EXPLORER = 'explorer'
export const PANEL_SEARCH = 'search'

export const sidebarPanel = ref(PANEL_EXPLORER)

export const readSidebarPanel = (storage) => {
  try {
    return storage.getItem(SIDEBAR_PANEL_KEY) === PANEL_SEARCH ? PANEL_SEARCH : PANEL_EXPLORER
  } catch (_) {
    return PANEL_EXPLORER
  }
}

export const writeSidebarPanel = (storage, panel) => {
  const next = panel === PANEL_SEARCH ? PANEL_SEARCH : PANEL_EXPLORER
  try {
    storage.setItem(SIDEBAR_PANEL_KEY, next)
  } catch (_) {
    // 写入失败不影响本次会话内切换。
  }
}

export const initSidebarPanel = (storage) => {
  sidebarPanel.value = readSidebarPanel(storage)
}

export const setSidebarPanel = (storage, panel) => {
  const next = panel === PANEL_SEARCH ? PANEL_SEARCH : PANEL_EXPLORER
  sidebarPanel.value = next
  writeSidebarPanel(storage, next)
}
