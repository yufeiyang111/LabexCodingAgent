// 菜单栏的展开状态与键盘行为：点击展开、mouseenter 切换、外部点击关闭、Alt+助记键。
//
// 菜单面板是 position: fixed 浮层，坐标来自标题的 getBoundingClientRect；
// 页面有 CSS zoom 时要除以 zoom，否则面板会偏离标题（见 MenuBar.vue）。
//
// 键盘走「高亮下标 + window keydown」，菜单项本身不抢焦点：焦点留在编辑器或文件树，
// Alt+F 之后直接用方向键与 Enter 操作，与 VS Code 一致。

import { reactive } from 'vue'
import { MENU_TITLES } from './useMenuItems.js'

export function useMenuBar({ getItems, getSubItems, onRun }) {
  const state = reactive({
    // 当前展开的菜单 id；空串表示没有菜单展开。
    openId: '',
    // 当前高亮的条目下标；-1 表示没有。子菜单展开时用 subIndex。
    index: -1,
    submenu: '',
    subIndex: -1,
  })

  const list = () => (state.submenu ? getSubItems(state.submenu) : getItems(state.openId))

  // 可操作的条目：分隔线与禁用项既不响应点击，键盘也不落在它们上面。
  const actionableIndexes = (items) =>
    items.map((item, i) => (item.separator || item.disabled ? -1 : i)).filter((i) => i >= 0)

  const close = () => {
    state.openId = ''
    state.index = -1
    state.submenu = ''
    state.subIndex = -1
  }

  const open = (id) => {
    state.openId = id
    state.index = -1
    state.submenu = ''
    state.subIndex = -1
  }

  const toggle = (id) => (state.openId === id ? close() : open(id))

  // mouseenter：已有菜单展开时切到相邻菜单（VS Code 的行为）。
  const onTitleEnter = (id) => {
    if (state.openId !== '' && state.openId !== id) open(id)
  }

  const currentItem = () => {
    const items = list()
    const index = state.submenu ? state.subIndex : state.index
    return index >= 0 ? items[index] || null : null
  }

  const move = (delta) => {
    const indexes = actionableIndexes(list())
    if (indexes.length === 0) return
    const current = state.submenu ? state.subIndex : state.index
    const pos = indexes.indexOf(current)
    let next = 0
    if (pos < 0) {
      next = delta > 0 ? indexes[0] : indexes[indexes.length - 1]
    } else {
      next = indexes[(pos + delta + indexes.length) % indexes.length]
    }
    if (state.submenu) state.subIndex = next
    else state.index = next
  }

  const stepMenu = (delta) => {
    const pos = MENU_TITLES.findIndex((menu) => menu.id === state.openId)
    if (pos < 0) return
    const next = MENU_TITLES[(pos + delta + MENU_TITLES.length) % MENU_TITLES.length]
    open(next.id)
  }

  const right = () => {
    if (state.submenu) return
    const item = currentItem()
    if (item && item.submenu) {
      state.submenu = item.submenu
      state.subIndex = -1
      return
    }
    stepMenu(1)
  }

  const left = () => {
    if (state.submenu) {
      state.submenu = ''
      state.subIndex = -1
      return
    }
    stepMenu(-1)
  }

  // runItem 执行一个条目：子菜单入口只展开子菜单，其余交给 onRun。
  const runItem = (item) => {
    if (!item || item.separator || item.disabled) return false
    if (item.submenu) {
      state.submenu = item.submenu
      state.subIndex = -1
      return true
    }
    const handled = onRun(item)
    close()
    return handled
  }

  const runCurrent = () => runItem(currentItem())

  const NAV_KEYS = ['Escape', 'ArrowDown', 'ArrowUp', 'ArrowRight', 'ArrowLeft', 'Enter']

  const onKeydown = (event) => {
    // Alt+助记键：任何时候都能打开对应菜单。
    if (event.altKey && !event.ctrlKey && !event.metaKey && !event.shiftKey) {
      const key = String(event.key || '').toUpperCase()
      const menu = MENU_TITLES.find((item) => item.mnemonic === key)
      if (menu) {
        event.preventDefault()
        event.stopImmediatePropagation()
        open(menu.id)
        return
      }
    }
    if (state.openId === '') return
    if (!NAV_KEYS.includes(event.key)) return
    event.preventDefault()
    // 工作台自己也监听 window keydown（Escape 把焦点交回文件树）：
    // 菜单开着的时候不能让同一下按键再被别处处理。
    event.stopImmediatePropagation()
    if (event.key === 'Escape') close()
    else if (event.key === 'ArrowDown') move(1)
    else if (event.key === 'ArrowUp') move(-1)
    else if (event.key === 'ArrowRight') right()
    else if (event.key === 'ArrowLeft') left()
    else runCurrent()
  }

  // 点击菜单栏以外的地方关闭。
  const onDocumentMouseDown = (event) => {
    if (state.openId === '') return
    const target = event.target
    if (target && typeof target.closest === 'function' && target.closest('.vsc-menubar')) return
    close()
  }

  return {
    state,
    list,
    open,
    close,
    toggle,
    onTitleEnter,
    onKeydown,
    onDocumentMouseDown,
    runItem,
    runCurrent,
  }
}
