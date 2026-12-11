// 工作台文件树状态：懒加载、分页续拉、展开集合与轮询刷新。
//
// 目录展开才拉子项；单页上限 200，用后端返回的 hasMore / nextOffset 续拉。
// 轮询只刷新「已展开的目录」，不碰未展开的子树。

import { computed, reactive, readonly } from 'vue'
import { SESSION_REASONS } from './labels.js'
import { sessionUnavailableReason, setSessionState } from './useSession.js'

export const TREE_PAGE_LIMIT = 200
export const WORKSPACE_POLL_MS = 2000

const state = reactive({
  projectId: null,
  // path -> { entries, nextOffset, hasMore, loaded, loading, error }；根目录的 key 是空串。
  nodes: {},
  // path -> true
  expanded: {},
  error: '',
})

const emptyNode = () => ({
  entries: [],
  nextOffset: 0,
  hasMore: false,
  loaded: false,
  loading: false,
  error: '',
})

const isUnauthenticated = (resp, code) =>
  resp.status === 401 ||
  code === 'session_expired' ||
  code === 'session_revoked' ||
  code === 'unauthorized'

async function fetchTreePage(projectId, path, offset) {
  const query = new URLSearchParams({
    projectId: String(projectId),
    path,
    offset: String(offset),
    limit: String(TREE_PAGE_LIMIT),
  })
  const resp = await fetch(`/api/workspace/tree?${query.toString()}`, {
    credentials: 'same-origin',
    cache: 'no-store',
  })
  const data = await resp.json().catch(() => null)
  return { resp, data }
}

// loadDir 拉一页目录；append=true 时续接在已有条目之后（分页），否则替换（首次或轮询刷新）。
export async function loadDir(path, { append = false } = {}) {
  const projectId = state.projectId
  if (projectId === null) return
  if (sessionUnavailableReason('workspace-read')) {
    state.error = sessionUnavailableReason('workspace-read')
    return
  }

  const node = state.nodes[path] || emptyNode()
  state.nodes = { ...state.nodes, [path]: { ...node, loading: true, error: '' } }

  try {
    const { resp, data } = await fetchTreePage(projectId, path, append ? node.nextOffset : 0)
    const code = data && data.code ? String(data.code) : ''
    if (!resp.ok || !data) {
      if (isUnauthenticated(resp, code)) {
        setSessionState('revoked', [], SESSION_REASONS.revoked)
      }
      state.nodes = {
        ...state.nodes,
        [path]: { ...node, loading: false, error: (data && data.message) || `HTTP ${resp.status}` },
      }
      return
    }
    const entries = Array.isArray(data.entries) ? data.entries : []
    state.nodes = {
      ...state.nodes,
      [path]: {
        entries: append ? [...node.entries, ...entries] : entries,
        nextOffset: Number.isFinite(data.nextOffset) ? data.nextOffset : entries.length,
        hasMore: Boolean(data.hasMore),
        loaded: true,
        loading: false,
        error: '',
      },
    }
    state.error = ''
  } catch (err) {
    state.nodes = { ...state.nodes, [path]: { ...node, loading: false, error: err.message } }
  }
}

export function selectProject(projectId) {
  state.projectId = projectId
  state.nodes = {}
  state.expanded = {}
  state.error = ''
  return loadDir('')
}

export function toggleDir(path) {
  if (state.expanded[path]) {
    const next = { ...state.expanded }
    delete next[path]
    state.expanded = next
    return Promise.resolve()
  }
  state.expanded = { ...state.expanded, [path]: true }
  const node = state.nodes[path]
  if (node && node.loaded) return Promise.resolve()
  return loadDir(path)
}

export function loadMore(path) {
  const node = state.nodes[path]
  if (!node || !node.hasMore || node.loading) return Promise.resolve()
  return loadDir(path, { append: true })
}

// refreshExpanded 是轮询入口：只重拉根与已展开的目录，保留展开状态。
export async function refreshExpanded() {
  if (state.projectId === null) return
  const paths = ['', ...Object.keys(state.expanded)]
  await Promise.all(paths.map((path) => loadDir(path)))
}

export const visibleRows = computed(() => {
  const rows = []
  const walk = (path, depth) => {
    const node = state.nodes[path]
    if (!node) return
    for (const entry of node.entries) {
      const expanded = Boolean(state.expanded[entry.path])
      rows.push({ ...entry, depth, expanded })
      if (entry.isDir && expanded) walk(entry.path, depth + 1)
    }
  }
  walk('', 0)
  return rows
})

export const uiWorkspace = readonly(state)
