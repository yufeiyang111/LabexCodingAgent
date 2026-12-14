// Side Bar 工作区下拉面板的状态与交互：展开/收起、筛选、键盘导航、外部点击关闭。
//
// 纯状态 + 可注入回调，便于在 Node 里不挂载 DOM 直接测试全部交互分支。
import { computed, reactive } from 'vue'
import { filterWorkspaces, workspaceKey } from './useWorkspaceFilter.js'

export function useWorkspacePicker({
  getCloud,
  getLocal,
  getOptions,
  isLoaded,
  hasExtraSection,
  onSelectWorkspace,
  onLoadWorkspaces,
  onOpenDialog,
}) {
  const state = reactive({
    open: false,
    query: '',
    activeIndex: -1,
  })

  const filtered = computed(() => filterWorkspaces(getCloud(), getLocal(), state.query))

  const hasAny = computed(() => (getCloud() || []).length > 0 || (getLocal() || []).length > 0)

  // 未加载完成时先按「有工作区」处理，避免冷启动轮询尚未回来时误打开管理对话框。
  const hasWorkspaces = computed(() => {
    if (isLoaded && !isLoaded()) return true
    if (hasExtraSection && hasExtraSection()) return true
    const cloudCount = (getCloud() || []).length
    const localCount = (getLocal() || []).length
    const optionCount = getOptions ? (getOptions() || []).length : 0
    return cloudCount + localCount + optionCount > 0
  })

  const onHeaderClick = () => {
    if (!hasWorkspaces.value) {
      if (onOpenDialog) onOpenDialog()
      return false
    }
    toggle()
    return true
  }

  // 只把存在的项列入键盘导航候选：目录不存在的项不可点、不参与 ↑↓。
  const selectableItems = computed(() => [
    ...filtered.value.cloud
      .filter((entry) => entry && entry.exists)
      .map((entry) => ({ key: workspaceKey(entry, 'cloud'), id: entry.projectId, kind: 'cloud', entry })),
    ...filtered.value.local
      .filter((entry) => entry && entry.exists)
      .map((entry) => ({ key: workspaceKey(entry, 'local'), id: entry.id, kind: 'local', entry })),
  ])

  const activeKey = computed(() => {
    const item = selectableItems.value[state.activeIndex]
    return item ? item.key : ''
  })

  const open = () => {
    state.open = true
    state.query = ''
    state.activeIndex = -1
    if (onLoadWorkspaces) onLoadWorkspaces()
  }

  const close = () => {
    state.open = false
    state.query = ''
    state.activeIndex = -1
  }

  const toggle = () => {
    if (state.open) close()
    else open()
  }

  const setQuery = (value) => {
    state.query = value
    state.activeIndex = String(value || '').trim() !== '' && selectableItems.value.length > 0 ? 0 : -1
  }

  const move = (delta) => {
    const len = selectableItems.value.length
    if (len === 0) {
      state.activeIndex = -1
      return
    }
    if (state.activeIndex < 0) {
      state.activeIndex = delta > 0 ? 0 : len - 1
      return
    }
    state.activeIndex = (state.activeIndex + delta + len) % len
  }

  const pickEntry = (entry, kind) => {
    if (!entry || !entry.exists) return false
    const id = kind === 'cloud' ? entry.projectId : entry.id
    close()
    if (onSelectWorkspace) return onSelectWorkspace(id, kind)
    return true
  }

  const onKeydown = (event) => {
    if (!state.open || !event) return false
    if (event.key === 'Escape') {
      if (event.preventDefault) event.preventDefault()
      if (event.stopPropagation) event.stopPropagation()
      close()
      return true
    }
    if (event.key === 'ArrowDown') {
      if (event.preventDefault) event.preventDefault()
      move(1)
      return true
    }
    if (event.key === 'ArrowUp') {
      if (event.preventDefault) event.preventDefault()
      move(-1)
      return true
    }
    if (event.key === 'Enter') {
      const target = selectableItems.value[state.activeIndex]
      if (!target) return false
      if (event.preventDefault) event.preventDefault()
      return pickEntry(target.entry, target.kind)
    }
    return false
  }

  const onDocumentMouseDown = (event) => {
    if (!state.open || !event || !event.target) return false
    const target = event.target
    if (typeof target.closest === 'function') {
      if (target.closest('.vsc-sidebar-header') || target.closest('.vsc-picker')) return false
    }
    close()
    return true
  }

  const openDialog = (options) => {
    close()
    if (onOpenDialog) onOpenDialog(options)
  }

  return {
    state,
    filtered,
    hasAny,
    hasWorkspaces,
    selectableItems,
    activeKey,
    open,
    close,
    toggle,
    onHeaderClick,
    setQuery,
    pickEntry,
    onKeydown,
    onDocumentMouseDown,
    openDialog,
  }
}
