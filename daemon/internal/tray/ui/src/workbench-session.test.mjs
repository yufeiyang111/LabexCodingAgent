// 会话恢复：上次打开的工作区、标签、激活标签、每个标签的光标与展开目录。
//
// 这些是「下次打开还是上次那个样子」的契约。两条硬约束：
//   1. 记录里的 workspaceId 与当前工作区不一致时整条丢弃——那是别的工作区的标签；
//   2. 恢复顺序是 工作区 → 展开目录 → 标签 → 激活标签，标签必须带 projectId 打开。
// 不恢复未保存的编辑内容：保存策略已经保证磁盘是最新的，再恢复缓冲区会造出第二套事实。

import assert from 'node:assert/strict'
import test from 'node:test'
import { readFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

import {
  captureSession,
  parseSession,
  readSession,
  SESSION_KEY,
  SESSION_SAVE_DELAY_MS,
  writeSession,
} from './composables/useWorkbenchSession.js'

const srcRoot = path.dirname(fileURLToPath(import.meta.url))
const read = (rel) => readFile(path.join(srcRoot, rel), 'utf8')

const fakeStorage = (initial = {}) => {
  const data = new Map(Object.entries(initial))
  return {
    data,
    getItem: (key) => (data.has(key) ? data.get(key) : null),
    setItem: (key, value) => data.set(key, String(value)),
    removeItem: (key) => data.delete(key),
  }
}

test('parseSession 夹取落盘记录：坏 JSON、缺字段、超长列表都退回可用形状', () => {
  assert.equal(parseSession(''), null)
  assert.equal(parseSession('{'), null, '坏 JSON 当没有记录，不报错')
  assert.equal(parseSession('null'), null)
  assert.equal(parseSession('[]'), null, '数组不是会话记录')

  const parsed = parseSession(
    JSON.stringify({
      workspaceId: 42,
      tabs: [
        { path: 'src/main.go', line: 12, column: 5, scrollTop: 240 },
        { path: '', line: 1 },
        null,
        { line: 3 },
        { path: 'README.md' },
      ],
      activePath: 'src/main.go',
      expanded: ['src', '', '  ', 7],
    }),
  )
  assert.equal(parsed.workspaceId, '', '非字符串 workspaceId 退成空串')
  assert.deepEqual(
    parsed.tabs.map((tab) => tab.path),
    ['src/main.go', 'README.md'],
    '没有 path 的条目必须丢掉',
  )
  assert.deepEqual(parsed.tabs[0], { path: 'src/main.go', line: 12, column: 5, scrollTop: 240 })
  assert.deepEqual(parsed.tabs[1], { path: 'README.md', line: 1, column: 1, scrollTop: 0 })
  assert.deepEqual(parsed.expanded, ['src'], '展开集合只留非空字符串')
  assert.equal(parsed.activePath, 'src/main.go')

  const negative = parseSession(
    JSON.stringify({ tabs: [{ path: 'a', line: -3, column: 0, scrollTop: -50 }] }),
  )
  assert.deepEqual(negative.tabs[0], { path: 'a', line: 1, column: 1, scrollTop: 0 })

  const many = parseSession(
    JSON.stringify({ tabs: Array.from({ length: 80 }, (_, i) => ({ path: `f${i}` })) }),
  )
  assert.equal(many.tabs.length, 40, '标签上限 40，防止一条坏记录把恢复拖到几十秒')
})

test('读写走同一个 localStorage 键，存储异常不抛错', () => {
  const storage = fakeStorage()
  const session = { workspaceId: '42', tabs: [{ path: 'a' }], activePath: 'a', expanded: [] }
  writeSession(storage, session)
  assert.equal(storage.data.has(SESSION_KEY), true)
  assert.equal(SESSION_KEY, 'labex-workbench-session')

  const readBack = readSession(storage)
  assert.equal(readBack.workspaceId, '42')
  assert.equal(readBack.tabs[0].path, 'a')

  const broken = {
    getItem() {
      throw new Error('denied')
    },
    setItem() {
      throw new Error('denied')
    },
  }
  assert.equal(readSession(broken), null)
  assert.doesNotThrow(() => writeSession(broken, session))
})

test('captureSession 记录标签顺序、激活标签与每个标签的光标', async () => {
  const { uiEditor } = await import('./composables/useEditor.js')
  const { uiWorkspace } = await import('./composables/useWorkspace.js')

  // 直接摆状态：captureSession 只读 uiEditor / uiWorkspace 这两个单例。
  // uiEditor 是 readonly 代理，只能改它指向的源对象——这里用 state 的写入函数摆。
  const { openFile, setCursor, setScrollTop, activateTab } = await import(
    './composables/useEditor.js'
  )
  const { selectProject, toggleDir } = await import('./composables/useWorkspace.js')
  const { setSessionState } = await import('./composables/useSession.js')
  const { installEditor, getByPath, filePayload } = await import('./test_helpers.mjs')

  setSessionState('ready', ['workspace-read', 'workspace-write'])
  const byPath = getByPath({
    'a.go': filePayload('a.go', 'package a\n'),
    'b.go': filePayload('b.go', 'package b\n'),
  })
  // 文件树与文件共用一个 GET 路由：路径里带 /api/workspace/tree 的走树响应。
  installEditor({
    get: async (url) =>
      url.startsWith('/api/workspace/tree')
        ? { ok: true, status: 200, async json() { return { entries: [], nextOffset: 0, hasMore: false } } }
        : byPath(url),
  })

  await openFile({ projectId: 42, path: 'a.go' })
  setCursor(7, 3)
  setScrollTop(120)
  await openFile({ projectId: 42, path: 'b.go' })
  await activateTab('42:b.go')

  // 展开集合通过真实的 toggleDir 摆出来（state.expanded 是只读代理，不能直接赋）。
  await selectProject(42)
  await toggleDir('src')
  await toggleDir('src/deep')

  const captured = captureSession(42)
  assert.equal(captured.workspaceId, '42')
  assert.deepEqual(captured.tabs, [
    { path: 'a.go', line: 7, column: 3, scrollTop: 120 },
    { path: 'b.go', line: 1, column: 1, scrollTop: 0 },
  ])
  assert.equal(captured.activePath, 'b.go', '激活标签按路径记，不按 tab id')
  assert.deepEqual(captured.expanded.sort(), ['src', 'src/deep'])
})

test('源码：恢复顺序是 工作区 → 展开目录 → 标签 → 激活标签', async () => {
  const session = await read('composables/useWorkbenchSession.js')

  const body = session.slice(session.indexOf('export async function restoreSession'))
  assert.match(body, /await restoreExpanded\(session\.expanded\)/)
  assert.match(body, /await openFile\(/)
  assert.match(body, /pendingPosition/)
  assert.match(body, /await activateTab\(/)
  // 工作区对不上就整条丢弃：别的工作区的标签用当前 projectId 打开只会一串 404。
  assert.match(body, /session\.workspaceId !== current/)
  assert.ok(
    body.indexOf('restoreExpanded') < body.indexOf('await openFile('),
    '目录先展开，标签后打开',
  )
  assert.ok(
    body.indexOf('await openFile(') < body.indexOf('await activateTab('),
    '激活标签必须在标签全部打开之后',
  )

  const workspace = await read('composables/useWorkspace.js')
  assert.match(workspace, /export async function restoreExpanded/)
  // 按层级从浅到深展开：父目录没加载、子目录却标着展开会漏掉中间层。
  assert.match(workspace, /sort\(\(a, b\) => a\.split\('\/'\)\.length - b\.split\('\/'\)\.length\)/)
})

test('源码：光标恢复在 setModel 之前取位置，不依赖 view state', async () => {
  const host = await read('components/MonacoHost.vue')
  const editor = await read('composables/useEditor.js')

  // 位置必须在 setModel 之前取：setModel 的重置事件会把标签记下的光标冲成 1:1。
  const watcher = host.slice(host.indexOf('watch(\n  () => props.tabId'))
  const pendingIdx = watcher.indexOf('const pending = tabPosition(tabId)')
  const setModelIdx = watcher.indexOf('editor.setModel(')
  assert.ok(pendingIdx >= 0, '切标签时必须取标签位置')
  assert.ok(setModelIdx > pendingIdx, '取位置必须早于 setModel')

  assert.match(host, /if \(!restored\) applyPosition\(pending\)/)
  assert.match(host, /applyPosition\(tabPosition\(props\.tabId\)\)/, '挂载时也要落位')
  assert.match(host, /editor\.setPosition\(\{ lineNumber: line, column \}\)/)

  // 滚动位置要能记下来：Monaco 的 view state 不跨重启。
  assert.match(host, /onDidScrollChange/)
  assert.match(host, /emit\('scroll', event\.scrollTop\)/)
  assert.match(editor, /export function setScrollTop/)
})

test('tabPosition 按 uid 或 id 都能取到光标与滚动位置', async () => {
  // useEditor 是模块级单例：状态型用例必须拿新实例，否则会看到前面用例留下的标签。
  const editor = await import(`./composables/useEditor.js?fresh=position`)
  const { setSessionState } = await import('./composables/useSession.js')
  const { installEditor, getByPath, filePayload } = await import('./test_helpers.mjs')

  setSessionState('ready', ['workspace-read', 'workspace-write'])
  installEditor({ get: getByPath({ 'a.go': filePayload('a.go', 'package a\n') }) })

  await editor.openFile({
    projectId: 42,
    path: 'a.go',
    pendingPosition: { line: 9, column: 12, scrollTop: 240 },
  })
  const tab = editor.uiEditor.tabs[0]

  // MonacoHost 拿的是 uid；只按 id 查会让恢复落空。
  const byUid = editor.tabPosition(tab.uid)
  assert.deepEqual(byUid, { line: 9, column: 12, scrollTop: 240 })
  assert.deepEqual(editor.tabPosition(tab.id), byUid, 'id 与 uid 必须查到同一条')
  // 不做一次性消费：切走再切回来还要用。
  assert.deepEqual(editor.tabPosition(tab.uid), byUid)
  assert.equal(editor.tabPosition('nope'), null)
})

test('setCursor 同时写回激活标签，captureSession 才拿得到光标', async () => {
  const editor = await import(`./composables/useEditor.js?fresh=cursor`)
  const { setSessionState } = await import('./composables/useSession.js')
  const { installEditor, getByPath, filePayload } = await import('./test_helpers.mjs')

  setSessionState('ready', ['workspace-read', 'workspace-write'])
  installEditor({ get: getByPath({ 'b.go': filePayload('b.go', 'package b\n') }) })

  await editor.openFile({ projectId: 42, path: 'b.go' })
  editor.setCursor(5, 7)
  assert.deepEqual(editor.uiEditor.tabs[0].cursor, { line: 5, column: 7 })
  assert.deepEqual(editor.uiEditor.cursor, { line: 5, column: 7 })
  // 落盘走 tabPosition，读的必须是同一个值。
  assert.deepEqual(editor.tabPosition(editor.uiEditor.tabs[0].uid), {
    line: 5,
    column: 7,
    scrollTop: 0,
  })
})

test('源码：关窗口与页面卸载时把会话落盘，切换工作区也会重写', async () => {
  const view = await read('views/WorkbenchView.vue')

  assert.match(view, /readSession\(window\.localStorage\)/)
  assert.match(view, /restoreSession\(projectId\.value, session\)/)
  assert.match(view, /flushSave\(\(\) => projectId\.value\)/)
  assert.match(view, /uiEditor\.tabs\.map\(\(tab\) => tab\.path\)/)
  assert.match(view, /Object\.keys\(uiWorkspace\.expanded\)/)
  assert.match(view, /scheduleSave\(\(\) => projectId\.value\)/)
  // 恢复必须等 restoreWorkspace 把工作区选好，否则 openFile 拿到 null 的 projectId。
  assert.match(view, /await restoreWorkspace\(\)/)
})

test('会话落盘延迟是 500ms：够合并连续输入，又不至于关窗口时丢', () => {
  assert.equal(SESSION_SAVE_DELAY_MS, 500)
})
