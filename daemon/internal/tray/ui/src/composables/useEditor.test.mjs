// 编辑器状态层契约：脏标记、自动保存、切换/关闭保存、失败不重试、轮询与 304。

import assert from 'node:assert/strict'
import test from 'node:test'
import { flushMicrotasks, installGlobals, makeJSONResponse } from '../test_helpers.mjs'
import { setSessionState, uiSession } from './useSession.js'

let seq = 0
const freshModule = () => import(`./useEditor.js?fresh=${++seq}`)

const flush = () => flushMicrotasks()

const filePayload = (path, content, overrides = {}) => ({
  path,
  content,
  size: content.length,
  mtime: 1000,
  ...overrides,
})

// installEditor 装 fetch 路由与可控定时器：定时器不自动触发，测试手动 runTimers()。
function installEditor({ get, post } = {}) {
  const calls = []
  const timers = []
  const globals = installGlobals({
    fetchImpl: async (url, init = {}) => {
      calls.push({ url, init, body: init.body })
      if (init.method === 'POST') {
        return post ? post(init) : makeJSONResponse(200, { path: 'x', size: 1, mtime: 2000 })
      }
      return get(url)
    },
  })
  globalThis.setTimeout = (fn, ms) => {
    timers.push({ fn, ms })
    return timers.length
  }
  globalThis.clearTimeout = (handle) => {
    if (handle) timers[handle - 1] = null
  }
  const runTimers = () => {
    for (const timer of timers) {
      if (timer) timer.fn()
    }
  }
  return { calls, timers, runTimers, ...globals }
}

const getByPath = (files, notModifiedMtime) => async (url) => {
  const query = new URL(url, 'http://127.0.0.1/').searchParams
  const path = query.get('path')
  const mtime = query.get('mtime')
  const file = files[path]
  if (!file) return makeJSONResponse(404, { code: 'not_found', message: '文件不存在' })
  if (mtime && notModifiedMtime && Number(mtime) === notModifiedMtime) {
    return { ok: false, status: 304, async json() { return null } }
  }
  return makeJSONResponse(200, file)
}

test('打开文件落地内容与 mtime，重复打开同一文件不重复请求', async () => {
  const m = await freshModule()
  setSessionState('ready', ['workspace-read', 'workspace-write'])
  const { calls } = installEditor({
    get: getByPath({ 'a.txt': filePayload('a.txt', 'hello\n') }),
  })

  await m.openFile({ projectId: 42, path: 'a.txt' })
  assert.equal(m.uiEditor.tabs.length, 1)
  assert.equal(m.activeTab.value.content, 'hello\n')
  assert.equal(m.activeTab.value.mtime, 1000)
  assert.equal(m.activeTab.value.dirty, false)
  assert.equal(m.activeTab.value.language, 'plaintext')

  await m.openFile({ projectId: 42, path: 'a.txt' })
  assert.equal(calls.filter((c) => c.url.startsWith('/api/workspace/file')).length, 1)
})

test('编辑后标记脏，空闲 1.5 秒自动保存并清除脏标记', async () => {
  const m = await freshModule()
  setSessionState('ready', ['workspace-read', 'workspace-write'])
  const { calls, timers, runTimers } = installEditor({
    get: getByPath({ 'a.txt': filePayload('a.txt', 'hello\n') }),
  })

  await m.openFile({ projectId: 42, path: 'a.txt' })
  m.updateContent(m.activeTab.value.id, 'hello world\n')
  assert.equal(m.activeTab.value.dirty, true)
  assert.equal(timers.length, 1)
  assert.equal(timers[0].ms, 1500)

  // 继续输入会重置计时，不会在旧计时点上保存。
  m.updateContent(m.activeTab.value.id, 'hello world!\n')
  assert.equal(timers.filter(Boolean).length, 1, '重置后只保留一个计时器')

  runTimers()
  await flush()

  const posts = calls.filter((c) => c.init.method === 'POST')
  assert.equal(posts.length, 1)
  assert.deepEqual(JSON.parse(posts[0].body), {
    projectId: 42,
    path: 'a.txt',
    content: 'hello world!\n',
  })
  assert.equal(m.activeTab.value.dirty, false)
  assert.equal(m.activeTab.value.mtime, 2000)
  assert.equal(m.activeTab.value.saveError, false)
})

test('保存进行中继续编辑：未写盘的新内容仍算脏，并由下一次自动保存写入', async () => {
  const m = await freshModule()
  setSessionState('ready', ['workspace-read', 'workspace-write'])
  let release
  const gate = new Promise((resolve) => {
    release = resolve
  })
  const { calls, runTimers } = installEditor({
    get: getByPath({ 'a.txt': filePayload('a.txt', 'a\n') }),
    post: async () => {
      await gate
      return makeJSONResponse(200, { path: 'a.txt', size: 1, mtime: 2000 })
    },
  })

  await m.openFile({ projectId: 42, path: 'a.txt' })
  m.updateContent(m.activeTab.value.id, 'first\n')
  const saving = m.saveActive()
  await flush()

  // 保存还在飞行中，用户继续输入：写盘的是 first，second 还没落盘。
  m.updateContent(m.activeTab.value.id, 'second\n')
  release()
  await saving
  await flush()

  assert.equal(m.activeTab.value.dirty, true, '飞行中编辑的内容没写盘，必须仍是脏文件')

  runTimers()
  await flush()
  const posts = calls.filter((c) => c.init.method === 'POST')
  assert.equal(posts.length, 2)
  assert.equal(JSON.parse(posts[0].body).content, 'first\n')
  assert.equal(JSON.parse(posts[1].body).content, 'second\n')
  assert.equal(m.activeTab.value.dirty, false)
})

test('切换文件与关闭标签前立即保存脏文件', async () => {
  const m = await freshModule()
  setSessionState('ready', ['workspace-read', 'workspace-write'])
  const { calls } = installEditor({
    get: getByPath({
      'a.txt': filePayload('a.txt', 'a\n'),
      'b.txt': filePayload('b.txt', 'b\n'),
    }),
  })

  await m.openFile({ projectId: 42, path: 'a.txt' })
  m.updateContent(m.activeTab.value.id, 'a edited\n')

  await m.openFile({ projectId: 42, path: 'b.txt' })
  let posts = calls.filter((c) => c.init.method === 'POST')
  assert.equal(posts.length, 1, '切换文件必须先保存')
  assert.equal(JSON.parse(posts[0].body).path, 'a.txt')
  assert.equal(m.activeTab.value.path, 'b.txt')

  m.updateContent(m.activeTab.value.id, 'b edited\n')
  await m.closeTab(m.activeTab.value.id)
  posts = calls.filter((c) => c.init.method === 'POST')
  assert.equal(posts.length, 2, '关闭标签必须先保存')
  assert.equal(JSON.parse(posts[1].body).path, 'b.txt')
  assert.equal(m.uiEditor.tabs.length, 1)
  assert.equal(m.activeTab.value.path, 'a.txt')
})

test('保存失败标红点并写状态栏，且不重试', async () => {
  const m = await freshModule()
  setSessionState('ready', ['workspace-read', 'workspace-write'])
  const { calls, runTimers } = installEditor({
    get: getByPath({ 'a.txt': filePayload('a.txt', 'a\n') }),
    post: () => makeJSONResponse(409, { code: 'write_failed', message: '磁盘被占用' }),
  })

  await m.openFile({ projectId: 42, path: 'a.txt' })
  m.updateContent(m.activeTab.value.id, 'a edited\n')
  await m.saveActive()

  assert.equal(m.activeTab.value.saveError, true, '失败必须标红点')
  assert.match(m.uiEditor.statusMessage, /磁盘被占用/)
  assert.equal(m.activeTab.value.dirty, true, '失败后仍然是脏文件')

  // 不重试：没有新的编辑就不得再发请求。
  runTimers()
  await flush()
  assert.equal(calls.filter((c) => c.init.method === 'POST').length, 1)
})

test('轮询：脏文件不拉，干净文件带 mtime，304 不重绘，200 才更新', async () => {
  const m = await freshModule()
  setSessionState('ready', ['workspace-read', 'workspace-write'])
  let current = filePayload('a.txt', 'a\n', { mtime: 1000 })
  const { calls } = installEditor({
    get: async (url) => {
      const query = new URL(url, 'http://127.0.0.1/').searchParams
      if (query.get('mtime') && Number(query.get('mtime')) === current.mtime) {
        return { ok: false, status: 304, async json() { return null } }
      }
      return makeJSONResponse(200, current)
    },
  })

  await m.openFile({ projectId: 42, path: 'a.txt' })
  const before = calls.length

  // 脏文件：轮询必须完全跳过，否则会冲掉编辑。
  m.updateContent(m.activeTab.value.id, 'editing\n')
  await m.pollActiveFile()
  assert.equal(calls.length, before, '脏文件不得轮询')
  assert.equal(m.activeTab.value.content, 'editing\n')

  // 回到干净状态后轮询：mtime 未变 → 304，内容不动。
  m.updateContent(m.activeTab.value.id, 'a\n')
  await m.pollActiveFile()
  assert.equal(m.activeTab.value.content, 'a\n')
  const lastCall = calls[calls.length - 1]
  assert.match(lastCall.url, /mtime=1000/)

  // 磁盘内容变了：200 才更新内容与 mtime。
  current = filePayload('a.txt', 'changed on disk\n', { mtime: 3000 })
  await m.pollActiveFile()
  assert.equal(m.activeTab.value.content, 'changed on disk\n')
  assert.equal(m.activeTab.value.mtime, 3000)
})

test('会话撤销后不再信任本地能力', async () => {
  const m = await freshModule()
  setSessionState('ready', ['workspace-read', 'workspace-write'])
  installEditor({
    get: async () => makeJSONResponse(401, { code: 'session_revoked', message: 'revoked' }),
  })

  await m.openFile({ projectId: 42, path: 'a.txt' })
  assert.equal(uiSession.mode, 'revoked')
  assert.equal(m.uiEditor.tabs.length, 0)
})

test('二进制与超限文件不建标签并如实记录原因', async () => {
  const m = await freshModule()
  setSessionState('ready', ['workspace-read', 'workspace-write'])
  installEditor({
    get: async (url) => {
      const path = new URL(url, 'http://127.0.0.1/').searchParams.get('path')
      if (path === 'bin.dat') {
        return makeJSONResponse(415, { code: 'binary_file', message: '二进制文件，不支持预览' })
      }
      return makeJSONResponse(413, { code: 'file_too_large', message: '文件超过大小上限' })
    },
  })

  await m.openFile({ projectId: 42, path: 'bin.dat' })
  assert.equal(m.uiEditor.tabs.length, 0)
  assert.match(m.uiEditor.error, /二进制文件/)

  await m.openFile({ projectId: 42, path: 'huge.bin' })
  assert.equal(m.uiEditor.tabs.length, 0)
  assert.match(m.uiEditor.error, /超过大小上限/)
})

test('大文件全量载入并原样保存，不做截断', async () => {
  const m = await freshModule()
  setSessionState('ready', ['workspace-read', 'workspace-write'])
  // 3 MB 文本：后端现在整份返回，前端必须原样持有并可保存。
  const big = 'line\n'.repeat(600_000)
  const { calls } = installEditor({
    get: getByPath({ 'big.txt': filePayload('big.txt', big) }),
  })

  await m.openFile({ projectId: 42, path: 'big.txt' })
  assert.equal(m.activeTab.value.content.length, big.length, '必须持有完整内容')
  assert.equal(m.activeTab.value.content, big)

  // 改一个字再保存：写回去的是完整内容加改动，不是前若干行。
  m.updateContent(m.activeTab.value.id, big + 'tail\n')
  await m.saveActive()

  const posts = calls.filter((c) => c.init.method === 'POST')
  assert.equal(posts.length, 1)
  const written = JSON.parse(posts[0].body).content
  assert.equal(written.length, big.length + 5, '保存的必须是完整内容')
  assert.ok(written.endsWith('tail\n'))
})

test('缺少 workspace-write 权限时保存不写盘并标红', async () => {
  const m = await freshModule()
  setSessionState('ready', ['workspace-read'])
  const { calls } = installEditor({
    get: getByPath({ 'a.txt': filePayload('a.txt', 'a\n') }),
  })

  await m.openFile({ projectId: 42, path: 'a.txt' })
  m.updateContent(m.activeTab.value.id, 'edited\n')
  await m.saveActive()

  assert.equal(calls.filter((c) => c.init.method === 'POST').length, 0)
  assert.equal(m.activeTab.value.saveError, true)
  assert.match(m.activeTab.value.saveMessage, /workspace-write/)
})

test('每个标签有稳定 uid，重命名目录后标签路径与语言一起改，uid 不变', async () => {
  const m = await freshModule()
  setSessionState('ready', ['workspace-read', 'workspace-write'])
  installEditor({
    get: getByPath({
      'src/a.js': filePayload('src/a.js', 'a\n'),
      'src/deep/b.ts': filePayload('src/deep/b.ts', 'b\n'),
      'other.txt': filePayload('other.txt', 'o\n'),
    }),
  })

  await m.openFile({ projectId: 42, path: 'src/a.js' })
  await m.openFile({ projectId: 42, path: 'src/deep/b.ts' })
  await m.openFile({ projectId: 42, path: 'other.txt' })
  const uidBefore = m.uiEditor.tabs.map((tab) => tab.uid)

  m.retargetTabs('src', 'lib')

  const paths = m.uiEditor.tabs.map((tab) => tab.path)
  assert.deepEqual(paths, ['lib/a.js', 'lib/deep/b.ts', 'other.txt'])
  assert.deepEqual(
    m.uiEditor.tabs.map((tab) => tab.uid),
    uidBefore,
    'uid 不变：Monaco 的 model 才能在重命名后继续持有撤销栈',
  )
  assert.deepEqual(
    m.uiEditor.tabs.map((tab) => tab.id),
    ['42:lib/a.js', '42:lib/deep/b.ts', '42:other.txt'],
  )
  // 重命名后按新路径保存，不能写到旧路径。
  await m.saveActive()
})

test('删除目录后关掉它与子目录下的标签', async () => {
  const m = await freshModule()
  setSessionState('ready', ['workspace-read', 'workspace-write'])
  installEditor({
    get: getByPath({
      'src/a.js': filePayload('src/a.js', 'a\n'),
      'src/deep/b.ts': filePayload('src/deep/b.ts', 'b\n'),
      'other.txt': filePayload('other.txt', 'o\n'),
    }),
  })

  await m.openFile({ projectId: 42, path: 'src/a.js' })
  await m.openFile({ projectId: 42, path: 'src/deep/b.ts' })
  await m.openFile({ projectId: 42, path: 'other.txt' })

  m.closeTabsUnder('src')
  assert.deepEqual(m.uiEditor.tabs.map((tab) => tab.path), ['other.txt'])
  assert.equal(m.activeTab.value.path, 'other.txt')
})

test('缩进按标签记忆，在 空格2 / 空格4 / Tab 之间循环', async () => {
  const m = await freshModule()
  setSessionState('ready', ['workspace-read', 'workspace-write'])
  installEditor({ get: getByPath({ 'a.txt': filePayload('a.txt', 'a\n') }) })

  await m.openFile({ projectId: 42, path: 'a.txt' })
  assert.equal(m.activeTab.value.tabSize, 2)
  assert.equal(m.activeTab.value.insertSpaces, true)

  m.cycleIndent(m.activeTab.value.id)
  assert.equal(m.activeTab.value.tabSize, 4)
  assert.equal(m.activeTab.value.insertSpaces, true)

  m.cycleIndent(m.activeTab.value.id)
  assert.equal(m.activeTab.value.insertSpaces, false)

  m.cycleIndent(m.activeTab.value.id)
  assert.equal(m.activeTab.value.tabSize, 2)
  assert.equal(m.activeTab.value.insertSpaces, true)
})
