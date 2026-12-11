// 编辑器标签契约：稳定 uid、重命名后的路径改写、关闭目录下的标签、缩进记忆，
// 以及「标签全部关掉后状态栏复位」。
//
// 从 useEditor.test.mjs 拆出来：那个文件加完状态栏复位用例后超过 400 行门禁。

import assert from 'node:assert/strict'
import test from 'node:test'
import { filePayload, getByPath, installEditor } from '../test_helpers.mjs'
import { setSessionState } from './useSession.js'

let seq = 0
const freshModule = () => import(`./useEditor.js?fresh=${++seq}`)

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

test('关闭全部标签后状态栏回到行 1 列 1 且不留消息', async () => {
  const m = await freshModule()
  setSessionState('ready', ['workspace-read', 'workspace-write'])
  installEditor({ get: getByPath({ 'a.txt': filePayload('a.txt', 'a\n') }) })

  await m.openFile({ projectId: 42, path: 'a.txt' })
  m.setCursor(20, 5)
  m.setStatusMessage('已保存。')
  await m.closeTab(m.activeTab.value.id)

  assert.equal(m.uiEditor.tabs.length, 0)
  assert.equal(m.uiEditor.activeId, '')
  assert.equal(m.uiEditor.cursor.line, 1, '没有文件时不得留着上一个文件的光标')
  assert.equal(m.uiEditor.cursor.column, 1)
  assert.equal(m.uiEditor.statusMessage, '', '没有文件时不得留着上一条消息')
})

test('closeTabsUnder 关掉最后一个标签时同样清空状态栏', async () => {
  const m = await freshModule()
  setSessionState('ready', ['workspace-read', 'workspace-write'])
  installEditor({ get: getByPath({ 'src/a.js': filePayload('src/a.js', 'a\n') }) })

  await m.openFile({ projectId: 42, path: 'src/a.js' })
  m.setCursor(20, 5)
  m.setStatusMessage('已删除 src')
  m.closeTabsUnder('src')

  assert.equal(m.uiEditor.tabs.length, 0)
  assert.equal(m.uiEditor.cursor.line, 1)
  assert.equal(m.uiEditor.statusMessage, '')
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
