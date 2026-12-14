// Activity Bar 的展开 / 折叠与宽度拖拽。
//
// 三件事都落 localStorage（本机窗口偏好，与主题、Side Bar 宽度同类）：
//   - 折叠状态（rail / expanded）
//   - 展开时的宽度（拖拽右边缘）
// 折叠态宽度固定，不参与拖拽：窄条只有图标，再宽也没有内容可放。
//
// 拖拽中只改运行时宽度，松手才落盘：每帧写 localStorage 没有意义。

import { ref } from 'vue'

export const ACTIVITYBAR_KEY = 'labex-workbench-activitybar'
export const ACTIVITYBAR_WIDTH_KEY = 'labex-workbench-activitybar-width'
export const ACTIVITYBAR_EXPANDED = 'expanded'
export const ACTIVITYBAR_RAIL = 'rail'

export const ACTIVITYBAR_WIDTH_DEFAULT = 180
export const ACTIVITYBAR_WIDTH_MIN = 140
export const ACTIVITYBAR_WIDTH_MAX = 320
// 折叠态宽度：只剩图标。与 --vsc-activitybar-width-rail 保持一致。
export const ACTIVITYBAR_RAIL_WIDTH = 48

export const activityBarExpanded = ref(true)
export const activityBarWidth = ref(ACTIVITYBAR_WIDTH_DEFAULT)

export const clampActivityBarWidth = (value) => {
  if (value === null || value === undefined || value === '') return ACTIVITYBAR_WIDTH_DEFAULT
  const width = Number(value)
  if (!Number.isFinite(width)) return ACTIVITYBAR_WIDTH_DEFAULT
  return Math.min(ACTIVITYBAR_WIDTH_MAX, Math.max(ACTIVITYBAR_WIDTH_MIN, Math.round(width)))
}

export const readActivityBarExpanded = (storage) => {
  try {
    return storage.getItem(ACTIVITYBAR_KEY) !== ACTIVITYBAR_RAIL
  } catch (_) {
    return true
  }
}

export const readActivityBarWidth = (storage) => {
  try {
    return clampActivityBarWidth(storage.getItem(ACTIVITYBAR_WIDTH_KEY))
  } catch (_) {
    return ACTIVITYBAR_WIDTH_DEFAULT
  }
}

export const writeActivityBarExpanded = (storage, expanded) => {
  try {
    storage.setItem(ACTIVITYBAR_KEY, expanded ? ACTIVITYBAR_EXPANDED : ACTIVITYBAR_RAIL)
  } catch (_) {
    // 存不进去不影响本次窗口内的展开状态。
  }
}

export const writeActivityBarWidth = (storage, width) => {
  try {
    storage.setItem(ACTIVITYBAR_WIDTH_KEY, String(clampActivityBarWidth(width)))
  } catch (_) {
    // 同上：拖拽本身仍然有效。
  }
}

export const initActivityBar = (storage) => {
  activityBarExpanded.value = readActivityBarExpanded(storage)
  activityBarWidth.value = readActivityBarWidth(storage)
}

export const setActivityBarExpanded = (storage, expanded) => {
  activityBarExpanded.value = Boolean(expanded)
  writeActivityBarExpanded(storage, activityBarExpanded.value)
}

export const toggleActivityBar = (storage) => {
  setActivityBarExpanded(storage, !activityBarExpanded.value)
}

// 拖拽中每帧调它：只改运行时值，不落盘。
export const applyActivityBarWidth = (value) => {
  activityBarWidth.value = clampActivityBarWidth(value)
}

export const commitActivityBarWidth = (storage) => {
  writeActivityBarWidth(storage, activityBarWidth.value)
}

// currentActivityBarWidth 给出该渲染的宽度：折叠态固定为窄条。
export const currentActivityBarWidth = (expanded, width) =>
  expanded ? clampActivityBarWidth(width) : ACTIVITYBAR_RAIL_WIDTH
