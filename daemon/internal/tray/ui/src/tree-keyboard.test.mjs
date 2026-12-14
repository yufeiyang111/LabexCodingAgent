// 文件树键盘导航契约：方向键映射、焦点模型、滚动跟随与 aria 同步。
//
// 焦点模型只允许二选一，这里钉死「纯焦点容器 + aria-activedescendant」：
// 容器 tabindex=0，行不加 tabindex。

import assert from 'node:assert/strict'
import test from 'node:test'
import { readFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const srcRoot = path.dirname(fileURLToPath(import.meta.url))
const read = (rel) => readFile(path.join(srcRoot, rel), 'utf8')

// stripComments：注释里写着「行不加 tabindex=0」，不能把说明当成实现。
const stripComments = (text) =>
  text.replace(/\/\*[\s\S]*?\*\//g, '').replace(/^\s*\/\/.*$/gm, '')

test('方向键 / Home / End / PageUp / PageDown / Enter 全映射', async () => {
  const keyboard = await read('composables/useTreeKeyboard.js')
  for (const [key, action] of [
    ['ArrowUp', 'up'],
    ['ArrowDown', 'down'],
    ['ArrowRight', 'right'],
    ['ArrowLeft', 'left'],
    ['Home', 'home'],
    ['End', 'end'],
    ['PageUp', 'pageUp'],
    ['PageDown', 'pageDown'],
    ['Enter', 'enter'],
  ]) {
    assert.match(keyboard, new RegExp(`${key}:\\s*'${action}'`), `${key} 必须映射到 ${action}`)
  }
})

test('→ 收起时展开、已展开则进入第一个子项；← 展开时收起、已收起则回父目录', async () => {
  const keyboard = await read('composables/useTreeKeyboard.js')
  const right = keyboard.slice(keyboard.indexOf("case 'right':"), keyboard.indexOf("case 'left':"))
  assert.match(right, /!row\.expanded/, '收起时必须展开')
  assert.match(right, /setFocusIndex\(focusIndex\.value \+ 1\)/, '已展开必须进入第一个子项')

  const left = keyboard.slice(keyboard.indexOf("case 'left':"), keyboard.indexOf("case 'enter':"))
  assert.match(left, /row\.expanded/, '展开时必须收起')
  assert.match(left, /parentIndexOf/, '已收起必须回到父目录')
})

test('Enter 打开文件或切换目录展开；带修饰键的组合键不归树处理', async () => {
  const keyboard = await read('composables/useTreeKeyboard.js')
  const enter = keyboard.slice(keyboard.indexOf("case 'enter':"))
  assert.match(enter, /onToggle\(row\)/)
  assert.match(enter, /onOpen\(row\)/)
  assert.match(keyboard, /event\.ctrlKey \|\| event\.metaKey \|\| event\.altKey/)
})

test('焦点模型是容器 tabindex=0 + aria-activedescendant，行不加 tabindex', async () => {
  const tree = await read('components/FileTree.vue')
  const row = await read('components/FileTreeRow.vue')

  assert.match(tree, /tabindex="0"/)
  assert.match(tree, /role="tree"/)
  assert.match(tree, /:aria-activedescendant="activeDescendant"/)
  assert.match(tree, /@keydown="onKeydown"/)
  assert.equal(
    /tabindex\s*=/.test(stripComments(row)),
    false,
    '行本身不得加 tabindex（避免与 aria-activedescendant 混用）',
  )
})

test('空树提示不进 visibleRows，也不参与键盘导航', async () => {
  const tree = await read('components/FileTree.vue')
  const keyboard = await read('composables/useTreeKeyboard.js')

  // 提示是树行容器的兄弟节点（v-else-if），不是 FileTreeRow。
  assert.match(tree, /v-else-if="showEmptyHint"/)
  assert.match(tree, /class="wb-tree-empty"/)
  // 焦点行只从 rows（visibleRows）取：空树时长度为 0，导航函数拿不到提示。
  assert.match(tree, /const rows = computed\(\(\) => visibleRows\.value\)/)
  assert.match(keyboard, /const rows = \(\) => getRows\(\) \|\| \[\]/)
  assert.match(keyboard, /if \(total === 0\) return 0/)
  // 提示本身不可聚焦、不可点（pointer-events: none），右键由视口接管。
  assert.match(tree, /@contextmenu="onViewportContextMenu"/)
  assert.equal(/data-row-index/.test(tree.split('wb-tree-empty')[1] || ''), false)
})

test('键盘移动时同步更新 aria-selected', async () => {
  const row = await read('components/FileTreeRow.vue')
  assert.match(row, /role="treeitem"/)
  assert.match(row, /:aria-selected="props\.focused \? 'true' : 'false'"/)
  assert.match(row, /:aria-expanded=/)
})

test('焦点行滚出视口时自动 scrollIntoView({ block: nearest })', async () => {
  const keyboard = await read('composables/useTreeKeyboard.js')
  assert.match(keyboard, /scrollIntoView\(\{ block: 'nearest' \}\)/)
  // 虚拟滚动下先按固定行高改 scrollTop，再做 nearest 校正。
  assert.match(keyboard, /el\.scrollTop = top/)
  assert.match(keyboard, /el\.scrollTop = top \+ rowHeight - viewHeight/)
})

test('焦点行有独立的 focus ring，与 hover / active 区分', async () => {
  const css = await read('styles/workbench.css')
  const focused = /\.wb-tree-row\.is-focused\s*\{([^}]*)\}/.exec(css)
  assert.ok(focused, 'workbench.css 必须定义 .wb-tree-row.is-focused')
  assert.match(focused[1], /outline:\s*1px solid var\(--vsc-tab-active-border-top\)/)
  assert.match(focused[1], /outline-offset:\s*-1px/)
})

test('全局快捷键：Ctrl+N / Ctrl+Shift+N / Ctrl+W / Ctrl+Tab / Ctrl+B / Ctrl+1..9 / Ctrl+P / Escape', async () => {
  const shortcuts = await read('composables/useWorkbenchShortcuts.js')
  assert.match(shortcuts, /key === 'n'/, 'Ctrl+N / Ctrl+Shift+N 新建文件或文件夹')
  assert.match(shortcuts, /key === 'w'/, 'Ctrl+W 关闭当前标签')
  assert.match(shortcuts, /key === 'b'/, 'Ctrl+B 折叠侧栏')
  assert.match(shortcuts, /key === 'p'/, 'Ctrl+P 快速打开')
  assert.match(shortcuts, /key === 'tab'/, 'Ctrl+Tab 切标签')
  assert.match(shortcuts, /event\.shiftKey \? -1 : 1/, 'Ctrl+Shift+Tab 上一个标签')
  assert.match(shortcuts, /\^\[1-9\]\$/)
  assert.match(shortcuts, /event\.key === 'Escape'/)
  // Ctrl+S 不在这里：MonacoHost 已经挂了。
  assert.equal(/key === 's'/.test(shortcuts), false, 'Ctrl+S 不得重复实现')
})
