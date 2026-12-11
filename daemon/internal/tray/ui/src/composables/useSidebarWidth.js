// Side Bar 宽度：夹取范围与 localStorage 持久化。
//
// 拖拽过程中只改运行时宽度（每帧写 localStorage 没有意义），松手才落盘。
// 读回来的值一律过夹取：旧版本或手工写入的越界值不能把侧栏撑到看不见编辑器。
//
// 与 useDesktopState 的主题键同类用途（都是本机窗口偏好），不新增持久化面。

import { ref } from 'vue'

export const SIDEBAR_WIDTH_KEY = 'labex-workbench-sidebar-width'
export const SIDEBAR_WIDTH_DEFAULT = 300
export const SIDEBAR_WIDTH_MIN = 170
export const SIDEBAR_WIDTH_MAX = 600

export const clampSidebarWidth = (value) => {
  // null / 空串是「没存过」，不是 0：Number(null) 是 0，直接夹取会把侧栏压到最小值。
  if (value === null || value === undefined || value === '') return SIDEBAR_WIDTH_DEFAULT
  const width = Number(value)
  if (!Number.isFinite(width)) return SIDEBAR_WIDTH_DEFAULT
  return Math.min(SIDEBAR_WIDTH_MAX, Math.max(SIDEBAR_WIDTH_MIN, Math.round(width)))
}

export const readSidebarWidth = (storage) => {
  try {
    return clampSidebarWidth(storage.getItem(SIDEBAR_WIDTH_KEY))
  } catch (_) {
    return SIDEBAR_WIDTH_DEFAULT
  }
}

export const writeSidebarWidth = (storage, width) => {
  try {
    storage.setItem(SIDEBAR_WIDTH_KEY, String(clampSidebarWidth(width)))
  } catch (_) {
    // 存不进去（如隐私模式）不影响拖拽：本次窗口内宽度仍然有效。
  }
}

// 模块级单例：Side Bar 只在工作台页出现，但宽度要跨页面切换与窗口重开保留。
export const sidebarWidth = ref(SIDEBAR_WIDTH_DEFAULT)

export const initSidebarWidth = (storage) => {
  sidebarWidth.value = readSidebarWidth(storage)
}

export const applySidebarWidth = (value) => {
  sidebarWidth.value = clampSidebarWidth(value)
}

export const commitSidebarWidth = (storage) => {
  writeSidebarWidth(storage, sidebarWidth.value)
}
