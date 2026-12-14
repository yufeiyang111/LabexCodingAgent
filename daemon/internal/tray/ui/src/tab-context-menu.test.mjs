// 标签右键菜单契约：菜单项的出现条件、关闭其他 / 关闭右侧 / 关闭全部的正确性。
//
// 关闭类动作直接驱动 useEditor 单例（node 里可跑），菜单项条件读源码断言。

import assert from 'node:assert/strict'
import test from 'node:test'
import { readFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { filePayload, getByPath, installEditor } from './test_helpers.mjs'
import { setSessionState } from './composables/useSession.js'

const srcRoot = path.dirname(fileURLToPath(import.meta.url))
const read = (rel) => readFile(path.join(srcRoot, rel), 'utf8')

let seq = 0
const freshEditor = () => import(`./composables/useEditor.js?fresh=${++seq}`)

const threeFiles = () =>
  installEditor({
    get: getByPath({
      'a.txt': filePayload('a.txt', 'a\n'),
      'b.txt': filePayload('b.txt', 'b\n'),
      'c.txt': filePayload('c.txt', 'c\n'),
    }),
  })

async function openThree(m) {
  await m.openFile({ projectId: 42, path: 'a.txt' })
  await m.openFile({ projectId: 42, path: 'b.txt' })
  await m.openFile({ projectId: 42, path: 'c.txt' })
}

test('只有 1 个标签时「关闭其他」不可用，多于 1 个才渲染', async () => {
  const menu = await read('composables/useTabContextMenu.js')
  const component = await read('components/TabContextMenu.vue')

  assert.match(menu, /const canCloseOthers = \(\) => uiEditor\.tabs\.length > 1/)
  const template = component.slice(component.indexOf('<template>'))
  assert.match(template, /v-if="props\.canCloseOthers"/)
  const chunk = template.split('<button').find((part) => part.includes('关闭其他'))
  assert.ok(chunk)
  assert.match(chunk, /v-if="props\.canCloseOthers"/)
})

test('当前是最后一个标签时「关闭右侧」不渲染', async () => {
  const menu = await read('composables/useTabContextMenu.js')
  const component = await read('components/TabContextMenu.vue')

  // 判定：目标下标必须严格小于最后一个下标。
  assert.match(menu, /const canCloseRight = \(\) =>/)
  assert.match(menu, /index >= 0 && index < uiEditor\.tabs\.length - 1/)
  const template = component.slice(component.indexOf('<template>'))
  const chunk = template.split('<button').find((part) => part.includes('关闭右侧'))
  assert.ok(chunk)
  assert.match(chunk, /v-if="props\.canCloseRight"/)
})

test('标签菜单是六项：关闭 / 关闭其他 / 关闭右侧 / 关闭全部 / 复制路径 / 在资源管理器中显示', async () => {
  const component = await read('components/TabContextMenu.vue')
  const template = component.slice(component.indexOf('<template>'))
  for (const label of ['关闭', '关闭其他', '关闭右侧', '关闭全部', '复制路径', '在资源管理器中显示']) {
    assert.ok(template.includes(label), `标签菜单必须包含「${label}」`)
  }
  // 复用 .wb-menu 样式，不另造一套。
  assert.match(component, /class="wb-menu"/)
  assert.match(component, /class="wb-menu-item"/)
  // 「全部保存」不进标签菜单：VS Code 也没有。
  assert.equal(/全部保存/.test(component), false, '标签菜单不得有「全部保存」')
})

test('closeOtherTabs 只留当前标签，其余先保存再关', async () => {
  const m = await freshEditor()
  setSessionState('ready', ['workspace-read', 'workspace-write'])
  const { calls } = threeFiles()
  await openThree(m)

  const bId = m.uiEditor.tabs[1].id
  m.updateContent(m.uiEditor.tabs[0].id, 'a edited\n')
  await m.closeOtherTabs(bId)

  assert.deepEqual(m.uiEditor.tabs.map((tab) => tab.path), ['b.txt'])
  assert.equal(m.uiEditor.activeId, bId)
  // 脏文件先保存：a.txt 的编辑必须已经写出去。
  const posts = calls.filter((c) => c.init.method === 'POST')
  assert.equal(posts.length, 1)
  assert.equal(JSON.parse(posts[0].body).path, 'a.txt')
})

test('closeTabsAfter 关掉右侧全部标签，当前标签保持激活', async () => {
  const m = await freshEditor()
  setSessionState('ready', ['workspace-read', 'workspace-write'])
  threeFiles()
  await openThree(m)

  const aId = m.uiEditor.tabs[0].id
  await m.activateTab(aId)
  await m.closeTabsAfter(aId)

  assert.deepEqual(m.uiEditor.tabs.map((tab) => tab.path), ['a.txt'])
  assert.equal(m.uiEditor.activeId, aId)
})

test('closeTabsAfter 对最后一个标签是空操作', async () => {
  const m = await freshEditor()
  setSessionState('ready', ['workspace-read', 'workspace-write'])
  threeFiles()
  await openThree(m)

  const lastId = m.uiEditor.tabs[2].id
  await m.closeTabsAfter(lastId)
  assert.equal(m.uiEditor.tabs.length, 3, '最后一个标签右侧没有标签可关')
})

test('关闭全部把标签清空并复位状态栏', async () => {
  const m = await freshEditor()
  setSessionState('ready', ['workspace-read', 'workspace-write'])
  threeFiles()
  await openThree(m)

  m.setCursor(9, 3)
  await m.closeAllTabs()
  assert.equal(m.uiEditor.tabs.length, 0)
  assert.equal(m.uiEditor.activeId, '')
  assert.equal(m.uiEditor.cursor.line, 1)
})

test('「全部保存」在文件菜单里，排在「保存」下面', async () => {
  const items = await read('composables/useMenuItems.js')
  const actions = await read('composables/useMenuActions.js')

  const fileMenu = items.slice(items.indexOf('file: ['), items.indexOf('edit: ['))
  const saveIndex = fileMenu.indexOf("{ id: 'save'")
  const saveAllIndex = fileMenu.indexOf("{ id: 'saveAll'")
  assert.ok(saveIndex >= 0 && saveAllIndex >= 0, '文件菜单必须有保存与全部保存')
  assert.ok(saveAllIndex > saveIndex, '「全部保存」必须排在「保存」下面')
  assert.match(actions, /'file\.saveAll': \(\) => saveAllDirty\(\)/)
})

test('标签右键菜单接到 EditorTabs 的 contextmenu 事件上', async () => {
  const tabs = await read('components/EditorTabs.vue')
  const view = await read('views/WorkbenchView.vue')

  assert.match(tabs, /@contextmenu="onTabContextMenu\(\$event, tab\)"/)
  assert.match(tabs, /emit\('contextmenu', event, tab\)/)
  assert.match(view, /@tab-contextmenu="onTabContextMenu"/)
  assert.match(view, /TabContextMenu/)
})
