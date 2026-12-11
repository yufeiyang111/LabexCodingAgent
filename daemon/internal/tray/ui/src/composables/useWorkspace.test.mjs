// 文件树状态层契约：懒加载、分页续拉、轮询只刷新已展开目录、项目切换重置。

import assert from 'node:assert/strict'
import test from 'node:test'
import { flushMicrotasks, installGlobals, makeJSONResponse } from '../test_helpers.mjs'
import { setSessionState, uiSession } from './useSession.js'

let seq = 0
const freshModule = () => import(`./useWorkspace.js?fresh=${++seq}`)

const flush = () => flushMicrotasks()

const entry = (name, isDir = false) => ({
  name,
  path: name,
  isDir,
  size: isDir ? 0 : 10,
  mtime: 1,
})

// installTree 按 path 返回一页（可以是函数，按 offset 返回不同页）；calls 记录每个请求。
function installTree(pages) {
  const calls = []
  const globals = installGlobals({
    fetchImpl: async (url) => {
      const query = new URL(url, 'http://127.0.0.1/').searchParams
      const path = query.get('path') || ''
      const offset = Number(query.get('offset') || 0)
      calls.push({ path, offset, limit: Number(query.get('limit') || 0), projectId: query.get('projectId') })
      const page = pages[path]
      if (!page) return makeJSONResponse(404, { code: 'not_found', message: '目录不存在' })
      return makeJSONResponse(200, typeof page === 'function' ? page(offset) : page)
    },
  })
  return { calls, ...globals }
}

test('目录懒加载：只请求根，展开才拉子项', async () => {
  const m = await freshModule()
  setSessionState('ready', ['workspace-read'])
  const { calls } = installTree({
    '': { entries: [entry('src', true), entry('README.md')], nextOffset: 2, hasMore: false },
    src: { entries: [entry('src/main.go')], nextOffset: 1, hasMore: false },
  })

  await m.selectProject(42)
  assert.deepEqual(calls.map((c) => c.path), [''])
  assert.equal(calls[0].projectId, '42')
  assert.equal(calls[0].limit, 200)

  await m.toggleDir('src')
  assert.deepEqual(calls.map((c) => c.path), ['', 'src'])
  assert.equal(m.uiWorkspace.nodes.src.entries.length, 1)

  // 已加载的目录再次展开不重复请求。
  await m.toggleDir('src')
  await m.toggleDir('src')
  assert.equal(calls.filter((c) => c.path === 'src').length, 1)
})

test('分页续拉：hasMore 时用 nextOffset 追加，不覆盖已有条目', async () => {
  const m = await freshModule()
  setSessionState('ready', ['workspace-read'])
  const { calls } = installTree({
    '': (offset) =>
      offset === 0
        ? { entries: [entry('a.txt'), entry('b.txt')], nextOffset: 2, hasMore: true }
        : { entries: [entry('c.txt'), entry('d.txt')], nextOffset: 4, hasMore: false },
  })

  await m.selectProject(7)
  assert.equal(m.uiWorkspace.nodes[''].hasMore, true)

  await m.loadMore('')
  assert.equal(calls[1].offset, 2)
  assert.equal(m.uiWorkspace.nodes[''].entries.length, 4, '续拉必须追加')
  assert.equal(m.uiWorkspace.nodes[''].hasMore, false)

  // 没有下一页时不再请求。
  const before = calls.length
  await m.loadMore('')
  assert.equal(calls.length, before)
})

test('轮询只刷新根与已展开目录，未展开的子树不请求', async () => {
  const m = await freshModule()
  setSessionState('ready', ['workspace-read'])
  const { calls } = installTree({
    '': { entries: [entry('src', true), entry('docs', true)], nextOffset: 2, hasMore: false },
    src: { entries: [entry('src/main.go')], nextOffset: 1, hasMore: false },
    docs: { entries: [entry('docs/readme.md')], nextOffset: 1, hasMore: false },
  })

  await m.selectProject(42)
  await m.toggleDir('src')
  const before = calls.length

  await m.refreshExpanded()
  const refreshed = calls.slice(before).map((c) => c.path).sort()
  assert.deepEqual(refreshed, ['', 'src'], 'docs 未展开，不得请求')
  assert.equal(m.uiWorkspace.expanded.src, true, '轮询不得丢掉展开状态')
})

test('visibleRows 按展开状态展平并带 depth', async () => {
  const m = await freshModule()
  setSessionState('ready', ['workspace-read'])
  installTree({
    '': { entries: [entry('src', true), entry('README.md')], nextOffset: 2, hasMore: false },
    src: { entries: [entry('src/main.go')], nextOffset: 1, hasMore: false },
  })

  await m.selectProject(42)
  assert.deepEqual(m.visibleRows.value.map((r) => `${r.depth}:${r.path}`), ['0:src', '0:README.md'])

  await m.toggleDir('src')
  assert.deepEqual(m.visibleRows.value.map((r) => `${r.depth}:${r.path}`), [
    '0:src',
    '1:src/main.go',
    '0:README.md',
  ])
  assert.equal(m.visibleRows.value[0].expanded, true)
})

test('有下一页的目录在自己的子项末尾插入「加载更多」行', async () => {
  const m = await freshModule()
  setSessionState('ready', ['workspace-read'])
  installTree({
    '': { entries: [entry('src', true), entry('README.md')], nextOffset: 2, hasMore: true },
    src: { entries: [entry('src/a.txt'), entry('src/b.txt')], nextOffset: 2, hasMore: true },
  })

  await m.selectProject(42)
  // 根目录（path 是空串）也必须有：旧实现只在末行父目录非空时才渲染。
  const rootRows = m.visibleRows.value
  assert.deepEqual(rootRows.map((r) => `${r.depth}:${r.path}`), ['0:src', '0:README.md', '1:'])
  const rootMore = rootRows[rootRows.length - 1]
  assert.equal(rootMore.kind, 'more')
  assert.equal(rootMore.name, '加载更多')

  // 夹在树中间的大目录也有自己的那一行，而不是只有末行才看得到。
  await m.toggleDir('src')
  assert.deepEqual(
    m.visibleRows.value.map((r) => `${r.depth}:${r.path}:${r.kind || 'row'}`),
    ['0:src:row', '1:src/a.txt:row', '1:src/b.txt:row', '2:src:more', '0:README.md:row', '1::more'],
  )
})

test('项目切换必须重置树与展开集合', async () => {
  const m = await freshModule()
  setSessionState('ready', ['workspace-read'])
  installTree({
    '': { entries: [entry('src', true)], nextOffset: 1, hasMore: false },
    src: { entries: [entry('src/main.go')], nextOffset: 1, hasMore: false },
  })

  await m.selectProject(42)
  await m.toggleDir('src')
  await m.selectProject(73)

  assert.equal(m.uiWorkspace.projectId, 73)
  assert.deepEqual(Object.keys(m.uiWorkspace.expanded), [])
  assert.equal(m.uiWorkspace.nodes.src, undefined)
})

test('轮询按已加载条数重新拉，不会把「加载更多」打回第一页', async () => {
  const m = await freshModule()
  setSessionState('ready', ['workspace-read'])
  const TOTAL = 600
  const page = (offset) => {
    const end = Math.min(offset + 200, TOTAL)
    const entries = []
    for (let i = offset; i < end; i += 1) entries.push(entry(`f${String(i).padStart(4, '0')}.txt`))
    return { entries, nextOffset: end, hasMore: end < TOTAL }
  }
  const { calls } = installTree({ '': page })

  await m.selectProject(42)
  assert.equal(m.uiWorkspace.nodes[''].entries.length, 200)
  await m.loadMore('')
  await m.loadMore('')
  assert.equal(m.uiWorkspace.nodes[''].entries.length, 600, '两次续拉到 600 项')

  const before = calls.length
  await m.refreshExpanded()
  assert.equal(m.uiWorkspace.nodes[''].entries.length, 600, '轮询不得让条数缩水')
  assert.equal(calls.length - before, 3, '600 条要分 3 页重拉')
  assert.equal(m.uiWorkspace.nodes[''].hasMore, false)
})

test('轮询期间外部新增的文件能出现在已加载的前 N 项里', async () => {
  const m = await freshModule()
  setSessionState('ready', ['workspace-read'])
  let files = ['a.txt', 'b.txt']
  const page = (offset) => {
    const entries = files.slice(offset, offset + 200).map((name) => entry(name))
    return { entries, nextOffset: offset + entries.length, hasMore: false }
  }
  installTree({ '': page })

  await m.selectProject(42)
  assert.deepEqual(m.uiWorkspace.nodes[''].entries.map((e) => e.name), ['a.txt', 'b.txt'])

  files = ['0-new.txt', 'a.txt', 'b.txt']
  await m.refreshExpanded()
  assert.deepEqual(
    m.uiWorkspace.nodes[''].entries.map((e) => e.name),
    ['0-new.txt', 'a.txt', 'b.txt'],
    '轮询不得跳过已分页目录：外部新增必须看得见',
  )
})

test('重命名与删除会同步改掉缓存与展开态的键', async () => {
  const m = await freshModule()
  setSessionState('ready', ['workspace-read'])
  installTree({
    '': { entries: [entry('docs', true)], nextOffset: 1, hasMore: false },
    docs: { entries: [entry('docs/readme.md')], nextOffset: 1, hasMore: false },
  })

  await m.selectProject(42)
  await m.toggleDir('docs')
  assert.equal(m.uiWorkspace.expanded.docs, true)

  m.renameNode('docs', 'docs2')
  assert.equal(m.uiWorkspace.expanded.docs, undefined)
  assert.equal(m.uiWorkspace.expanded.docs2, true)
  assert.equal(m.uiWorkspace.nodes.docs2.loaded, true)

  m.dropNode('docs2')
  assert.equal(m.uiWorkspace.expanded.docs2, undefined)
  assert.equal(m.uiWorkspace.nodes.docs2, undefined)
})

test('目录读取失败如实记录，不伪造条目', async () => {
  const m = await freshModule()
  setSessionState('ready', ['workspace-read'])
  installTree({
    '': { entries: [entry('src', true)], nextOffset: 1, hasMore: false },
  })

  await m.selectProject(42)
  await m.toggleDir('src')

  const node = m.uiWorkspace.nodes.src
  assert.equal(node.entries.length, 0)
  assert.equal(node.loaded, false)
  assert.match(node.error, /目录不存在/)
})

test('会话撤销后不再信任本地能力', async () => {
  const m = await freshModule()
  setSessionState('ready', ['workspace-read'])
  installGlobals({
    fetchImpl: async () => makeJSONResponse(401, { code: 'session_revoked', message: 'revoked' }),
  })

  await m.selectProject(42)
  assert.equal(uiSession.mode, 'revoked')
  assert.match(m.uiWorkspace.nodes[''].error, /revoked/)
})

test('缺少 workspace-read 权限时不发请求', async () => {
  const m = await freshModule()
  setSessionState('ready', ['sync'])
  const { fetchCalls } = installTree({})

  await m.selectProject(42)
  await flush()

  assert.equal(fetchCalls.length, 0)
  assert.match(m.uiWorkspace.error, /workspace-read/)
})
