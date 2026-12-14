// 命令面板（Ctrl+Shift+P）：不新建第二套命令注册表，直接从 MENU_ITEMS 与 MENU_ACTIONS 派生。
//
// 额外补充少量非菜单动作（如折叠侧边栏、切换页面），这些动作不进入 MENU_ACTIONS，
// 以保持「MENU_ITEMS 与 MENU_ACTIONS 严格一一对应」的既有契约不变。

import { computed, reactive } from 'vue'
import { itemsOf, MENU_TITLES, menuActionId } from './useMenuItems.js'
import { MENU_ACTIONS } from './useMenuActions.js'
import { scorePath } from './useQuickOpen.js'

// deriveMenuCommands 遍历全部菜单，提取出在 MENU_ACTIONS 里有实现的动作。
export function deriveMenuCommands() {
  const commands = []
  for (const title of MENU_TITLES) {
    for (const item of itemsOf(title.id)) {
      if (item.separator || item.submenu) continue
      const id = menuActionId(title.id, item.id)
      const run = MENU_ACTIONS[id]
      if (typeof run !== 'function') continue
      commands.push({
        id,
        label: item.label,
        group: title.label,
        accelerator: item.accelerator || '',
        run,
      })
    }
  }
  return commands
}

export function buildPaletteCommands(extraCommands = []) {
  const base = deriveMenuCommands()
  const extra = Array.isArray(extraCommands)
    ? extraCommands.filter((cmd) => cmd && cmd.id && typeof cmd.run === 'function')
    : []
  return [...base, ...extra]
}

function scoreCommand(cmd, query) {
  const labelScore = scorePath(cmd.label, query)
  const fullScore = scorePath(`${cmd.group} ${cmd.label}`, query)
  const idScore = scorePath(cmd.id, query)
  if (labelScore >= 0) return labelScore + 2000
  if (fullScore >= 0) return fullScore + 500
  return idScore
}

export function useCommandPalette({ getExtraCommands, onBeforeOpen } = {}) {
  const state = reactive({ open: false, query: '', index: 0 })

  const allCommands = computed(() =>
    buildPaletteCommands(getExtraCommands ? getExtraCommands() : []),
  )

  const results = computed(() => {
    const query = state.query.trim()
    const list = allCommands.value
    if (query === '') return list
    return list
      .map((cmd) => ({ cmd, score: scoreCommand(cmd, query) }))
      .filter((item) => item.score >= 0)
      .sort((a, b) => b.score - a.score || a.cmd.label.localeCompare(b.cmd.label))
      .map((item) => item.cmd)
  })

  const open = () => {
    if (onBeforeOpen) onBeforeOpen()
    state.open = true
    state.query = ''
    state.index = 0
  }

  const close = () => {
    state.open = false
    state.query = ''
    state.index = 0
  }

  const toggle = () => {
    if (state.open) close()
    else open()
  }

  const clampIndex = (index) => {
    const total = results.value.length
    if (total === 0) return 0
    return Math.min(Math.max(0, index), total - 1)
  }

  const pick = (index) => {
    const cmd = results.value[index]
    if (!cmd) return false
    close()
    cmd.run()
    return true
  }

  const onKeydown = (event) => {
    if (!state.open) return false
    if (event.key === 'Escape') {
      event.preventDefault()
      if (event.stopPropagation) event.stopPropagation()
      close()
      return true
    }
    if (event.key === 'ArrowDown') {
      event.preventDefault()
      state.index = clampIndex(state.index + 1)
      return true
    }
    if (event.key === 'ArrowUp') {
      event.preventDefault()
      state.index = clampIndex(state.index - 1)
      return true
    }
    if (event.key === 'Enter') {
      event.preventDefault()
      pick(state.index)
      return true
    }
    return false
  }

  const setQuery = (value) => {
    state.query = value
    state.index = 0
  }

  return { state, allCommands, results, open, close, toggle, pick, onKeydown, setQuery }
}
