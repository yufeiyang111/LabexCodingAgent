// 文件树键盘导航：方向键 / Home / End / PageUp / PageDown / Enter。
//
// 焦点模型二选一，这里选「纯焦点容器 + aria-activedescendant」：容器 tabindex=0，
// 行本身不加 tabindex。虚拟滚动下行的 DOM 会被回收，roving tabindex 需要在回收时
// 把焦点还给容器，反而更绕。
//
// 方向键只移动焦点行，不改变展开态；展开/收起只在 → ← Enter 上发生。

import { nextTick, ref } from 'vue'

export const TREE_KEY_ACTIONS = {
  ArrowUp: 'up',
  ArrowDown: 'down',
  ArrowRight: 'right',
  ArrowLeft: 'left',
  Home: 'home',
  End: 'end',
  PageUp: 'pageUp',
  PageDown: 'pageDown',
  Enter: 'enter',
}

export function useTreeKeyboard({ getRows, rowHeight, getViewportEl, onToggle, onOpen }) {
  const focusIndex = ref(0)

  const rows = () => getRows() || []

  const clampIndex = (index) => {
    const total = rows().length
    if (total === 0) return 0
    return Math.min(Math.max(0, index), total - 1)
  }

  const focusRow = () => rows()[focusIndex.value] || null

  // reveal 先按固定行高把虚拟滚动视口滚到包含焦点行，再让浏览器做一次 nearest 校正。
  // 前者是虚拟滚动的权威手段；后者负责亚像素与容器 padding 造成的偏差。
  const reveal = () => {
    const el = getViewportEl()
    if (!el) return
    const top = focusIndex.value * rowHeight
    const viewHeight = el.clientHeight
    if (top < el.scrollTop) {
      el.scrollTop = top
    } else if (top + rowHeight > el.scrollTop + viewHeight) {
      el.scrollTop = top + rowHeight - viewHeight
    }
    nextTick(() => {
      const rowEl = el.querySelector(`[data-row-index="${focusIndex.value}"]`)
      if (rowEl && typeof rowEl.scrollIntoView === 'function') {
        rowEl.scrollIntoView({ block: 'nearest' })
      }
    })
  }

  const setFocusIndex = (index) => {
    focusIndex.value = clampIndex(index)
    reveal()
  }

  const parentIndexOf = (index) => {
    const list = rows()
    const row = list[index]
    if (!row || row.depth === 0) return -1
    for (let i = index - 1; i >= 0; i -= 1) {
      if (list[i].depth === row.depth - 1) return i
    }
    return -1
  }

  const pageSize = () => {
    const el = getViewportEl()
    const height = el ? el.clientHeight : 0
    return Math.max(1, Math.floor(height / rowHeight) - 1)
  }

  const applyAction = (action) => {
    const list = rows()
    const row = focusRow()
    switch (action) {
      case 'up':
        setFocusIndex(focusIndex.value - 1)
        return true
      case 'down':
        setFocusIndex(focusIndex.value + 1)
        return true
      case 'home':
        setFocusIndex(0)
        return true
      case 'end':
        setFocusIndex(list.length - 1)
        return true
      case 'pageUp':
        setFocusIndex(focusIndex.value - pageSize())
        return true
      case 'pageDown':
        setFocusIndex(focusIndex.value + pageSize())
        return true
      case 'right':
        // 收起时展开；已展开则进入第一个子项。
        if (!row || !row.isDir) return false
        if (!row.expanded) onToggle(row)
        else setFocusIndex(focusIndex.value + 1)
        return true
      case 'left': {
        // 展开时收起；已收起则回到父目录。
        if (row && row.isDir && row.expanded) {
          onToggle(row)
          return true
        }
        const parent = parentIndexOf(focusIndex.value)
        if (parent < 0) return false
        setFocusIndex(parent)
        return true
      }
      case 'enter':
        if (!row) return false
        if (row.isDir) onToggle(row)
        else onOpen(row)
        return true
      default:
        return false
    }
  }

  // onKeydown 只处理纯按键：带 Ctrl/Meta/Alt 的组合键留给全局快捷键。
  const onKeydown = (event) => {
    if (event.ctrlKey || event.metaKey || event.altKey) return
    const action = TREE_KEY_ACTIONS[event.key]
    if (!action) return
    if (!applyAction(action)) return
    event.preventDefault()
    event.stopPropagation()
  }

  // focusTo 把焦点行对到指定路径（面包屑定位、右键菜单目标）。
  const focusTo = (path) => {
    const index = rows().findIndex((row) => row.path === path)
    if (index >= 0) setFocusIndex(index)
  }

  return { focusIndex, focusRow, setFocusIndex, focusTo, onKeydown, reveal }
}
