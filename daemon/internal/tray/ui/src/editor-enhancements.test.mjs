// 批次 B 契约：标签拖拽重排、Ctrl+Shift+T 关闭栈恢复、编辑器偏好持久化与状态栏语言覆盖。

import assert from 'node:assert/strict'
import test from 'node:test'
import { readFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { filePayload, getByPath, installEditor } from './test_helpers.mjs'
import { setSessionState } from './composables/useSession.js'
import {
  DEFAULT_EDITOR_PREFS,
  EDITOR_FONT_SIZE_DEFAULT,
  EDITOR_FONT_SIZE_MAX,
  EDITOR_FONT_SIZE_MIN,
  EDITOR_PREFS_KEY,
  initEditorPrefs,
  readEditorPrefs,
  resetEditorFontSize,
  stepEditorFontSize,
  toggleMinimap,
  toggleRenderWhitespace,
  toggleWordWrap,
  uiEditorPrefs,
} from './composables/useEditorPrefs.js'
import { LANGUAGE_OPTIONS, languageLabel } from './composables/languages.js'
import { deriveMenuCommands } from './composables/useCommandPalette.js'

const srcRoot = path.dirname(fileURLToPath(import.meta.url))
const read = (rel) => readFile(path.join(srcRoot, rel), 'utf8')

let seq = 0
const freshEditor = () => import(`./composables/useEditor.js?b=${++seq}`)

const fakeStorage = (initial = {}) => {
  const data = new Map(Object.entries(initial))
  return {
    data,
    getItem: (key) => (data.has(key) ? data.get(key) : null),
    setItem: (key, value) => data.set(key, String(value)),
  }
}

test('B1: moveTab 调整标签顺序并被 captureSession 保留', async () => {
  const editor = await import('./composables/useEditor.js')
  const { captureSession } = await import('./composables/useWorkbenchSession.js')
  setSessionState('ready', ['workspace-read', 'workspace-write'])
  installEditor({
    get: getByPath({
      'a.js': filePayload('a.js', 'a\n'),
      'b.js': filePayload('b.js', 'b\n'),
      'c.js': filePayload('c.js', 'c\n'),
    }),
  })
  await editor.closeAllTabs({ recordClosed: false })
  await editor.openFile({ projectId: 42, path: 'a.js' })
  await editor.openFile({ projectId: 42, path: 'b.js' })
  await editor.openFile({ projectId: 42, path: 'c.js' })

  editor.moveTab('42:a.js', 2)
  assert.deepEqual(editor.uiEditor.tabs.map((t) => t.path), ['b.js', 'c.js', 'a.js'])
  editor.moveTab('42:c.js', -9)
  assert.deepEqual(editor.uiEditor.tabs.map((t) => t.path), ['c.js', 'b.js', 'a.js'])
  assert.deepEqual(captureSession(42).tabs.map((t) => t.path), ['c.js', 'b.js', 'a.js'])
})

test('B2: closeTab 入关闭栈并受上限限制，reopenClosedTab 恢复文件与光标', async () => {
  const m = await freshEditor()
  setSessionState('ready', ['workspace-read', 'workspace-write'])
  const pages = {}
  for (let i = 0; i < 25; i += 1) pages[`f${i}.txt`] = filePayload(`f${i}.txt`, `line ${i}\n`)
  installEditor({ get: getByPath(pages) })

  for (let i = 0; i < 25; i += 1) {
    await m.openFile({ projectId: 42, path: `f${i}.txt` })
    m.setCursor(i + 1, 2)
    m.setScrollTop((i + 1) * 10)
    await m.closeTab(`42:f${i}.txt`)
  }
  assert.equal(m.uiEditor.closedCount, m.CLOSED_TABS_MAX, '关闭栈不超过 CLOSED_TABS_MAX')

  const reopened = await m.reopenClosedTab()
  assert.equal(reopened, true)
  assert.equal(m.activeTab.value.path, 'f24.txt')
  assert.deepEqual(m.activeTab.value.cursor, { line: 25, column: 2 })
  assert.equal(m.activeTab.value.scrollTop, 250)

  // closeOtherTabs 按语义将关掉的标签入栈，closeTabsUnder 从关闭栈剔除已删路径。
  await m.openFile({ projectId: 42, path: 'f1.txt' })
  await m.openFile({ projectId: 42, path: 'f2.txt' })
  await m.closeOtherTabs('42:f2.txt')
  assert.equal(await m.reopenClosedTab(), true)
  assert.equal(m.activeTab.value.path, 'f1.txt')

  m.closeTabsUnder('f1.txt')
  await m.closeAllTabs({ recordClosed: false })
  assert.equal(m.uiEditor.closedCount, 0)
})

test('B3: useEditorPrefs 读写 localStorage、夹取字号并响应查看菜单开关', () => {
  const storage = fakeStorage({
    [EDITOR_PREFS_KEY]: JSON.stringify({
      wordWrap: 'invalid',
      minimap: true,
      fontSize: 999,
      renderWhitespace: 'all',
    }),
  })
  const parsed = readEditorPrefs(storage)
  assert.deepEqual(parsed, {
    wordWrap: 'off',
    minimap: true,
    fontSize: EDITOR_FONT_SIZE_MAX,
    renderWhitespace: 'all',
  })

  initEditorPrefs(fakeStorage())
  assert.deepEqual({ ...uiEditorPrefs }, DEFAULT_EDITOR_PREFS)

  const out = fakeStorage()
  initEditorPrefs(out)
  toggleWordWrap(out)
  toggleMinimap(out)
  toggleRenderWhitespace(out)
  stepEditorFontSize(out, -100)
  assert.equal(uiEditorPrefs.wordWrap, 'on')
  assert.equal(uiEditorPrefs.minimap, true)
  assert.equal(uiEditorPrefs.renderWhitespace, 'all')
  assert.equal(uiEditorPrefs.fontSize, EDITOR_FONT_SIZE_MIN)
  resetEditorFontSize(out)
  assert.equal(uiEditorPrefs.fontSize, EDITOR_FONT_SIZE_DEFAULT)

  const persisted = JSON.parse(out.data.get(EDITOR_PREFS_KEY))
  assert.equal(persisted.wordWrap, 'on')
  assert.equal(persisted.minimap, true)

  // 命令面板自动派生查看偏好项，无需另外注册。
  const cmdIds = new Set(deriveMenuCommands().map((c) => c.id))
  for (const id of ['file.reopenEditor', 'view.wordWrap', 'view.minimap', 'view.renderWhitespace', 'view.editorFontSizeUp']) {
    assert.ok(cmdIds.has(id), `命令面板必须包含 ${id}`)
  }
})

test('B4: setTabLanguage 仅在会话内覆盖当前标签语言，不写盘、不标脏', async () => {
  const m = await freshEditor()
  setSessionState('ready', ['workspace-read', 'workspace-write'])
  const { calls } = installEditor({ get: getByPath({ 'notes.txt': filePayload('notes.txt', '# md\n') }) })

  await m.openFile({ projectId: 42, path: 'notes.txt' })
  assert.equal(m.activeTab.value.language, 'plaintext')

  m.setTabLanguage(m.activeTab.value.id, 'markdown')
  assert.equal(m.activeTab.value.language, 'markdown')
  assert.equal(m.activeTab.value.dirty, false)
  assert.equal(calls.filter((c) => c.init.method === 'POST').length, 0)
  assert.ok(LANGUAGE_OPTIONS.some((item) => item.id === 'markdown'))
  assert.equal(languageLabel('markdown'), 'Markdown')
})

test('批次 B 源码契约：原生拖拽、勾选态、Monaco updateOptions、状态栏语言覆盖说明', async () => {
  const tabs = await read('components/EditorTabs.vue')
  const host = await read('components/MonacoHost.vue')
  const bar = await read('components/EditorStatusBar.vue')
  const menu = await read('components/MenuBar.vue')
  const actions = await read('composables/useMenuActions.js')
  const shortcuts = await read('composables/useWorkbenchShortcuts.js')
  const css = await read('styles/workbench.css')

  assert.match(tabs, /draggable="true"/)
  assert.match(tabs, /@dragover="onDragOver/)
  assert.match(tabs, /@drop="onDrop/)
  assert.match(css, /\.wb-tab\.is-drop-before/)
  assert.match(css, /\.wb-tab\.is-drop-after/)

  assert.match(shortcuts, /key === 't' && event\.shiftKey/)
  assert.match(menu, /isMenuItemChecked/)
  assert.equal(/<AppIcon\b/.test(menu), false, '菜单栏不得使用 AppIcon')
  assert.match(actions, /MENU_ITEM_CHECKED/)

  assert.match(host, /editor\.updateOptions/)
  assert.equal(/localStorage|sessionStorage|indexedDB/.test(host), false)

  assert.match(bar, /仅本次会话覆盖当前标签，关闭标签即失效/)
  assert.match(bar, /emit\('change-language', id\)/)
  assert.match(bar, /currentZoom/)
})
