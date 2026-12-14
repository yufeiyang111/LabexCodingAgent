// 工作台文件树状态：懒加载、分页续拉、展开集合与轮询刷新。
//
// 目录展开才拉子项；单页上限 200，用后端返回的 hasMore / nextOffset 续拉。
// 轮询只刷新「已展开的目录」，不碰未展开的子树。

import { computed, reactive, readonly } from 'vue'
import { SESSION_REASONS } from './labels.js'
import { sessionUnavailableReason, setSessionState } from './useSession.js'
import { clearSelection, dropSelected, renameSelected } from './useTreeSelection.js'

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
  notFound: false,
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

const pageEntries = (data) => (Array.isArray(data.entries) ? data.entries : [])

// applyPage 把一页结果写回节点；append=true 时续接在已有条目之后（分页），否则替换。
function applyPage(path, node, data, append) {
  const entries = pageEntries(data)
  state.nodes = {
    ...state.nodes,
    [path]: {
      entries: append ? [...node.entries, ...entries] : entries,
      nextOffset: Number.isFinite(data.nextOffset) ? data.nextOffset : entries.length,
      hasMore: Boolean(data.hasMore),
      loaded: true,
      loading: false,
      notFound: false,
      error: '',
    },
  }
  state.error = ''
}

function applyPageError(path, node, resp, data) {
  const code = data && data.code ? String(data.code) : ''
  if (resp && isUnauthenticated(resp, code)) {
    setSessionState('revoked', [], SESSION_REASONS.revoked)
  }
  // 根目录不存在属于工作区用户态（由编辑区空态引导），不作为侧栏红色读取错误展示。
  const missingRoot = path === '' && resp && resp.status === 404 && code === 'not_found'
  state.nodes = {
    ...state.nodes,
    [path]: {
      ...node,
      entries: missingRoot ? [] : node.entries,
      nextOffset: missingRoot ? 0 : node.nextOffset,
      hasMore: missingRoot ? false : node.hasMore,
      loaded: missingRoot ? true : node.loaded,
      loading: false,
      notFound: missingRoot,
      error: missingRoot ? '' : (data && data.message) || `HTTP ${resp ? resp.status : 0}`,
    },
  }
  if (missingRoot) state.error = ''
}

// loadDir 拉一页目录；append=true 时续接在已有条目之后（分页），否则替换（首次加载）。
//
// loading 只在用户主动触发（展开、续拉）时置位：轮询每 2 秒一次，
// 让每个目录都转圈等于没有加载态。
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
    if (!resp.ok || !data) {
      applyPageError(path, node, resp, data)
      return
    }
    applyPage(path, node, data, append)
  } catch (err) {
    state.nodes = { ...state.nodes, [path]: { ...node, loading: false, error: err.message } }
  }
}

// reloadDir 按 keepCount 条重新拉一个目录（轮询用）。
//
// 单页上限是 TREE_PAGE_LIMIT，超过一页的目录要连续拉几页才能让条数不缩水：
// 用户点过两次「加载更多」拉到 600 项，轮询如果只拉第一页就会被打回 200 项。
// 不用「轮询跳过已分页目录」那种偷懒方案——那样用户看不到外部新增的文件。
export async function reloadDir(path, keepCount) {
  const projectId = state.projectId
  if (projectId === null) return
  const node = state.nodes[path] || emptyNode()
  // 用户正在展开或续拉这个目录：轮询让路，否则两边会互相覆盖条目。
  if (node.loading) return
  if (!Number.isFinite(keepCount) || keepCount <= TREE_PAGE_LIMIT) {
    return reloadFirstPage(path, node)
  }

  if (sessionUnavailableReason('workspace-read')) {
    state.error = sessionUnavailableReason('workspace-read')
    return
  }

  let entries = []
  let offset = 0
  let hasMore = true
  try {
    while (hasMore && entries.length < keepCount) {
      const { resp, data } = await fetchTreePage(projectId, path, offset)
      if (!resp.ok || !data) {
        applyPageError(path, node, resp, data)
        return
      }
      const page = pageEntries(data)
      entries = entries.concat(page)
      offset = Number.isFinite(data.nextOffset) ? data.nextOffset : entries.length
      hasMore = Boolean(data.hasMore)
      if (page.length === 0) break
    }
  } catch (err) {
    state.nodes = { ...state.nodes, [path]: { ...node, error: err.message } }
    return
  }

  state.nodes = {
    ...state.nodes,
    [path]: { entries, nextOffset: offset, hasMore, loaded: true, loading: false, error: '' },
  }
  state.error = ''
}

// reloadFirstPage 是轮询里「一页放得下」的常规路径：拉第一页整体替换，不动 loading。
async function reloadFirstPage(path, node) {
  if (sessionUnavailableReason('workspace-read')) {
    state.error = sessionUnavailableReason('workspace-read')
    return
  }
  try {
    const { resp, data } = await fetchTreePage(state.projectId, path, 0)
    if (!resp.ok || !data) {
      applyPageError(path, node, resp, data)
      return
    }
    applyPage(path, node, data, false)
  } catch (err) {
    state.nodes = { ...state.nodes, [path]: { ...node, error: err.message } }
  }
}

export function selectProject(projectId) {
  state.projectId = projectId
  state.nodes = {}
  state.expanded = {}
  state.error = ''
  clearSelection()
  return loadDir('')
}

// clearWorkspace 清空当前工作区（「文件 → 关闭文件夹」）：不留任何已加载的目录与展开态。
export function clearWorkspace() {
  state.projectId = null
  state.nodes = {}
  state.expanded = {}
  state.error = ''
  clearSelection()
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

// collapseAll 收起全部已展开目录，保留已加载的缓存（不重新请求）。
//
// 重新展开时 toggleDir 看到 node.loaded 为真就直接返回，用户不会看到第二次加载。
export function collapseAll() {
  state.expanded = {}
}

export function loadMore(path) {
  const node = state.nodes[path]
  if (!node || !node.hasMore || node.loading) return Promise.resolve()
  return loadDir(path, { append: true })
}

// expandTo 把从根到 target 的每一层目录都展开并加载，用于面包屑定位。
//
// includeLast=false 时只展开到父目录（最后一段是文件本身，不能当目录拉）。
export async function expandTo(target, { includeLast = false } = {}) {
  const segments = String(target || '')
    .split('/')
    .filter(Boolean)
  const last = includeLast ? segments.length : segments.length - 1
  let path = ''
  for (let i = 0; i < last; i += 1) {
    path = path === '' ? segments[i] : `${path}/${segments[i]}`
    if (!state.expanded[path]) await toggleDir(path)
  }
}

// restoreExpanded 按落盘记录恢复展开集合（上次会话的文件树状态）。
//
// 逐层展开而不是一次性把 expanded 全打开：每一层都要真的拉一次目录，
// 否则父目录没加载、子目录却标着展开，visibleRows 会漏掉中间那层。
// 目录已经不存在时 toggleDir 会拿到 404，跳过即可——不因为一个失效目录
// 就把整棵树的恢复中断。
export async function restoreExpanded(paths) {
  if (!Array.isArray(paths) || paths.length === 0) return
  const sorted = [...paths].sort((a, b) => a.split('/').length - b.split('/').length)
  for (const path of sorted) {
    if (!path || state.expanded[path]) continue
    await toggleDir(path)
  }
}

// renameNode 把 from 及其子目录的缓存与展开态整体挪到 to。
//
// 只改键，不改条目内容：紧跟着的 refreshExpanded 会按新路径重新拉一遍。
export function renameNode(from, to) {
  if (!from || !to || from === to) return
  const prefix = `${from}/`
  const remap = (key) => {
    if (key === from) return to
    if (key.startsWith(prefix)) return `${to}${key.slice(from.length)}`
    return key
  }
  const nodes = {}
  for (const [key, value] of Object.entries(state.nodes)) nodes[remap(key)] = value
  const expanded = {}
  for (const key of Object.keys(state.expanded)) expanded[remap(key)] = true
  state.nodes = nodes
  state.expanded = expanded
  renameSelected(from, to)
}

// dropNode 丢掉 path 及其子目录的缓存与展开态（删除后调用）。
export function dropNode(path) {
  if (!path) return
  const prefix = `${path}/`
  const gone = (key) => key === path || key.startsWith(prefix)
  const nodes = {}
  for (const [key, value] of Object.entries(state.nodes)) {
    if (!gone(key)) nodes[key] = value
  }
  const expanded = {}
  for (const key of Object.keys(state.expanded)) {
    if (!gone(key)) expanded[key] = true
  }
  state.nodes = nodes
  state.expanded = expanded
  dropSelected(path)
}

// refreshExpanded 是轮询入口：只重拉根与已展开的目录，保留展开状态与已加载条数。
export async function refreshExpanded() {
  if (state.projectId === null) return
  const paths = ['', ...Object.keys(state.expanded)]
  await Promise.all(
    paths.map((path) => {
      const node = state.nodes[path]
      return reloadDir(path, node ? node.entries.length : 0)
    }),
  )
}

export const visibleRows = computed(() => {
  const rows = []
  const walk = (path, depth) => {
    const node = state.nodes[path]
    if (!node) return
    for (const entry of node.entries) {
      const expanded = Boolean(state.expanded[entry.path])
      const child = entry.isDir ? state.nodes[entry.path] : null
      rows.push({
        ...entry,
        depth,
        expanded,
        // 该目录自己的子项正在拉取（用户刚点开）：行右侧显示旋转指示器。
        loading: Boolean(child && child.loading),
      })
      if (entry.isDir && expanded) walk(entry.path, depth + 1)
    }
    // 该目录还有下一页：在自己的子项末尾放一行「加载更多」。
    //
    // 必须做成行而不是滚动区底部的按钮：底部按钮只能表达「末行所属的目录」，
    // 根目录（path 是空串）与后面还有别的目录的大目录都拿不到它。
    if (node.hasMore) {
      rows.push({ kind: 'more', path, depth: depth + 1, name: '加载更多' })
    }
  }
  walk('', 0)
  return rows
})

// rootLoading 只在「根目录第一次还没回来」时为真，用于树区域的居中加载文案。
export const rootLoading = computed(() => {
  const node = state.nodes['']
  return Boolean(node && node.loading) || (state.projectId !== null && !node)
})

export const uiWorkspace = readonly(state)
