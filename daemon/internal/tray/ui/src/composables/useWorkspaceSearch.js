// 工作区内容搜索（Ctrl+Shift+F → GET /api/workspace/find）。
//
// 状态区分四种反馈：尚未搜索 / 正在搜索 / 无命中 / 已截断（truncated）或出错；
// 不在本地造假数据，权限不足时直接复用 sessionUnavailableReason('workspace-read')。

import { computed, reactive } from 'vue'
import { SESSION_REASONS } from './labels.js'
import { isUnauthenticated } from './useEditorIO.js'
import { sessionUnavailableReason, setSessionState } from './useSession.js'

export const SEARCH_RESULT_LIMIT = 200
export const SEARCH_DEBOUNCE_MS = 220

export function groupSearchMatches(matches) {
  if (!Array.isArray(matches) || matches.length === 0) return []
  const byPath = new Map()
  for (const item of matches) {
    if (!item || !item.path) continue
    let group = byPath.get(item.path)
    if (!group) {
      const idx = item.path.lastIndexOf('/')
      group = {
        path: item.path,
        fileName: idx < 0 ? item.path : item.path.slice(idx + 1),
        dirPath: idx < 0 ? '' : item.path.slice(0, idx),
        items: [],
      }
      byPath.set(item.path, group)
    }
    group.items.push(item)
  }
  return [...byPath.values()]
}

export function useWorkspaceSearch({ getProjectId }) {
  const state = reactive({
    query: '',
    include: '',
    caseSensitive: false,
    matches: [],
    truncated: false,
    scannedFiles: 0,
    loading: false,
    searched: false,
    error: '',
  })

  let seq = 0
  let debounceTimer = null
  let activeController = null

  const cancelPending = () => {
    if (debounceTimer !== null) {
      clearTimeout(debounceTimer)
      debounceTimer = null
    }
    if (activeController) {
      activeController.abort()
      activeController = null
    }
  }

  const reset = () => {
    seq += 1
    cancelPending()
    state.matches = []
    state.truncated = false
    state.scannedFiles = 0
    state.loading = false
    state.searched = false
    state.error = ''
  }

  const runSearch = async () => {
    if (debounceTimer !== null) {
      clearTimeout(debounceTimer)
      debounceTimer = null
    }
    const q = state.query
    if (q.trim() === '') {
      reset()
      return
    }
    const projectId = getProjectId ? getProjectId() : null
    if (projectId === null || projectId === undefined) {
      state.matches = []
      state.truncated = false
      state.scannedFiles = 0
      state.searched = false
      state.error = '请先打开文件夹'
      return
    }
    const reason = sessionUnavailableReason('workspace-read')
    if (reason) {
      state.error = reason
      return
    }

    if (activeController) {
      activeController.abort()
      activeController = null
    }
    const controller = typeof AbortController !== 'undefined' ? new AbortController() : null
    activeController = controller
    const mySeq = ++seq

    state.loading = true
    state.error = ''
    try {
      const params = new URLSearchParams({
        projectId: String(projectId),
        q,
        mode: 'content',
        limit: String(SEARCH_RESULT_LIMIT),
      })
      if (state.caseSensitive) params.set('caseSensitive', 'true')
      if (state.include.trim() !== '') params.set('include', state.include.trim())

      const resp = await fetch(`/api/workspace/find?${params.toString()}`, {
        credentials: 'same-origin',
        cache: 'no-store',
        signal: controller ? controller.signal : undefined,
      })
      const data = await resp.json().catch(() => null)
      if (mySeq !== seq) return

      if (!resp.ok || !data) {
        const code = data && data.code ? String(data.code) : ''
        if (isUnauthenticated(resp, code)) {
          setSessionState('revoked', [], SESSION_REASONS.revoked)
        }
        state.matches = []
        state.truncated = false
        state.scannedFiles = 0
        state.searched = true
        state.error = (data && data.message) || `搜索失败（HTTP ${resp.status}）`
        return
      }

      state.matches = Array.isArray(data.matches) ? data.matches : []
      state.truncated = Boolean(data.truncated)
      state.scannedFiles = Number.isFinite(data.scannedFiles) ? data.scannedFiles : 0
      state.searched = true
      state.error = ''
    } catch (err) {
      if (err && err.name === 'AbortError') return
      if (mySeq !== seq) return
      state.matches = []
      state.truncated = false
      state.searched = true
      state.error = `搜索请求失败：${err.message}`
    } finally {
      if (mySeq === seq) {
        state.loading = false
        activeController = null
      }
    }
  }

  const scheduleSearch = () => {
    if (debounceTimer !== null) clearTimeout(debounceTimer)
    if (state.query.trim() === '') {
      reset()
      return
    }
    debounceTimer = setTimeout(() => {
      debounceTimer = null
      runSearch()
    }, SEARCH_DEBOUNCE_MS)
  }

  const setQuery = (value) => {
    state.query = String(value || '')
    scheduleSearch()
  }

  const setInclude = (value) => {
    state.include = String(value || '')
    if (state.query.trim() !== '') scheduleSearch()
  }

  const toggleCaseSensitive = () => {
    state.caseSensitive = !state.caseSensitive
    if (state.query.trim() !== '') runSearch()
  }

  const grouped = computed(() => groupSearchMatches(state.matches))

  return {
    state,
    grouped,
    runSearch,
    reset,
    cancelPending,
    setQuery,
    setInclude,
    toggleCaseSensitive,
  }
}
