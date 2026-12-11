// 快速打开（Ctrl+P）：只在已加载的树节点里做模糊匹配，不新增后端接口。
//
// 匹配范围是所有 state.nodes 里已加载的条目，所以展开过的目录越多能搜到的越多。
// 已加载节点太少导致体验差时，再考虑加 GET /api/workspace/find 做服务端遍历。

import { computed, reactive } from 'vue'

export const QUICK_OPEN_MAX = 50

// scorePath 给一个路径打匹配分；不匹配返回 -1。
//
// 打分只做三件事：文件名整串命中加最多分；连续命中段越多越好；首次命中越靠前越好。
// 不做编辑距离——那对「记得文件名片段」的场景反而更差。
export function scorePath(path, query) {
  const needle = String(query || '').toLowerCase()
  if (needle === '') return 0
  const hay = String(path || '').toLowerCase()
  const base = hay.split('/').pop() || ''

  let cursor = 0
  let runs = 0
  let lastHit = -2
  let firstHit = -1
  for (const ch of needle) {
    const at = hay.indexOf(ch, cursor)
    if (at < 0) return -1
    if (firstHit < 0) firstHit = at
    if (at === lastHit + 1) runs += 1
    lastHit = at
    cursor = at + 1
  }
  const baseBonus = base.includes(needle) ? 1000 : 0
  return baseBonus + runs * 10 - firstHit
}

export function useQuickOpen({ getRows, onPick }) {
  const state = reactive({ open: false, query: '', index: 0 })

  const results = computed(() => {
    const query = state.query.trim()
    // 只列文件：目录行与「加载更多」行都不是可打开的文件。
    const candidates = (getRows() || []).filter((row) => !row.isDir && row.kind !== 'more')
    if (query === '') return candidates.slice(0, QUICK_OPEN_MAX)
    return candidates
      .map((row) => ({ row, score: scorePath(row.path, query) }))
      .filter((item) => item.score >= 0)
      .sort((a, b) => b.score - a.score || a.row.path.localeCompare(b.row.path))
      .slice(0, QUICK_OPEN_MAX)
      .map((item) => item.row)
  })

  const open = () => {
    state.open = true
    state.query = ''
    state.index = 0
  }

  const close = () => {
    state.open = false
    state.query = ''
    state.index = 0
  }

  const clampIndex = (index) => {
    const total = results.value.length
    if (total === 0) return 0
    return Math.min(Math.max(0, index), total - 1)
  }

  const pick = (index) => {
    const row = results.value[index]
    if (!row) return
    close()
    onPick(row)
  }

  const onKeydown = (event) => {
    if (!state.open) return false
    if (event.key === 'Escape') {
      event.preventDefault()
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

  return { state, results, open, close, pick, onKeydown, setQuery }
}
