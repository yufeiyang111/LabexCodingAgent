// 工作台功能补齐与交互打磨的结构契约：加载态、轮询分页、右键菜单、面包屑、
// 标签溢出、文件类型图标、滚动条、空态、状态栏可点、快速打开、看板与设置页扁平化。
//
// 读源码断言：node --test 不带 DOM，.vue 也无法直接 import。
// 从 workbench.test.mjs 拆出来：两个文件都贴着 400 行门禁。

import assert from 'node:assert/strict'
import test from 'node:test'
import { readFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const srcRoot = path.dirname(fileURLToPath(import.meta.url))
const read = (rel) => readFile(path.join(srcRoot, rel), 'utf8')

// stripComments 去掉注释再断言「不得出现某 API」：注释里说明为什么不用它，
// 不该让断言把说明文字当成实现。
const stripComments = (text) =>
  text.replace(/\/\*[\s\S]*?\*\//g, '').replace(/^\s*\/\/.*$/gm, '')
// ===== 功能补齐与交互打磨 =====

test('加载态被渲染：树行旋转指示器、根目录读取文案、编辑器打开文案、标签保存中', async () => {
  const row = await read('components/FileTreeRow.vue')
  const tree = await read('components/FileTree.vue')
  const view = await read('views/WorkbenchView.vue')
  const tabs = await read('components/EditorTabs.vue')
  const workspace = await read('composables/useWorkspace.js')

  // node.loading 渲染成行右侧的 12px 旋转指示器（纯 CSS keyframes）。
  assert.match(workspace, /loading: Boolean\(child && child\.loading\)/)
  assert.match(row, /props\.row\.loading/)
  assert.match(row, /SpinnerIcon/)

  // 首次加载根目录：树区域居中文案。
  assert.match(workspace, /export const rootLoading/)
  assert.match(tree, /rootLoading/)
  assert.match(tree, /正在读取…/)

  // 编辑器：打开文件期间不留空白。
  assert.match(view, /uiEditor\.loading/)
  assert.match(view, /正在打开文件…/)

  // 标签：保存中显示 spinner。
  assert.match(tabs, /tab\.saving/)
  assert.match(tabs, /SpinnerIcon/)
})

test('轮询不得把「加载更多」拉出来的分页打回去', async () => {
  const workspace = await read('composables/useWorkspace.js')
  // 轮询按已加载条数重新拉，而不是只拉第一页。
  assert.match(workspace, /export async function reloadDir\(path, keepCount\)/)
  assert.match(workspace, /while \(hasMore && entries\.length < keepCount\)/)
  assert.match(workspace, /reloadDir\(path, node \? node\.entries\.length : 0\)/)
  // 不许用「轮询跳过已分页目录」这种偷懒方案。
  assert.equal(
    /hasMore[\s\S]{0,80}return/.test(workspace.slice(workspace.indexOf('export async function refreshExpanded'))),
    false,
    'refreshExpanded 不得因为 hasMore 就跳过目录',
  )
  // 轮询不置 loading：否则每个目录每 2 秒转一次圈。
  assert.match(workspace, /if \(node\.loading\) return/)
})

test('文件树右键菜单存在，且删除用就地确认而不是 window.confirm', async () => {
  const menu = await read('components/TreeContextMenu.vue')
  const composable = await read('composables/useTreeContextMenu.js')
  const view = await read('views/WorkbenchView.vue')

  assert.match(view, /TreeContextMenu/)
  assert.match(view, /useTreeContextMenu/)
  assert.match(menu, /class="wb-menu"/)
  for (const label of ['新建文件', '新建文件夹', '重命名', '复制相对路径', '删除']) {
    assert.ok(menu.includes(label), `菜单必须包含「${label}」`)
  }
  assert.match(menu, /is-danger/, '删除项必须用危险色')
  assert.match(composable, /state\.mode === 'delete'/)
  assert.equal(
    /window\.confirm\s*\(/.test(stripComments(menu) + stripComments(composable)),
    false,
    '不得用 window.confirm',
  )
  // 点击外部关闭。
  assert.match(menu, /addEventListener\('mousedown'/)
  assert.match(menu, /emit\('close'\)/)
})

test('右键菜单的四个动作全部走后端接口，路径拼接只在本地做', async () => {
  const composable = await read('composables/useTreeContextMenu.js')
  assert.match(composable, /writeFile\(\{ projectId, path, content: '', create: true \}\)/)
  assert.match(composable, /makeDir\(\{ projectId, path \}\)/)
  assert.match(composable, /renamePath\(\{ projectId, from: target\.path, to \}\)/)
  assert.match(composable, /deletePath\(\{ projectId, path: target\.path \}\)/)
  assert.match(composable, /navigator\.clipboard\.writeText/)
  // 重命名目录后必须把打开的标签一起改路径，否则保存会写到旧路径。
  const view = await read('views/WorkbenchView.vue')
  assert.match(view, /retargetTabs\(from, to\)/)
  assert.match(view, /closeTabsUnder\(path\)/)
})

test('新建文件夹不把它当文件打开，新建文件才打开', async () => {
  const view = await read('views/WorkbenchView.vue')
  const composable = await read('composables/useTreeContextMenu.js')

  // 两个动作都要告诉调用方新建的是文件还是目录。
  assert.match(composable, /onCreated\(path, false\)/)
  assert.match(composable, /onCreated\(path, true\)/)
  // 打开目录会得到后端的「path 不是文件」。
  assert.match(view, /if \(!isDir\) await openFile/)
  // 提示必须等 openFile 结束再写：openFile 成功会清掉 statusMessage。
  assert.match(view, /await openFile\(\{ projectId: projectId\.value, path \}\)/)
  assert.match(view, /setStatusMessage\(isDir \?/)
})

test('面包屑组件存在，点目录段只在树里定位', async () => {
  const crumbs = await read('components/WorkspaceBreadcrumbs.vue')
  const view = await read('views/WorkbenchView.vue')
  const workspace = await read('composables/useWorkspace.js')

  assert.match(crumbs, /class="wb-breadcrumbs"/)
  assert.match(crumbs, /emit\('reveal', segment\.path, segment\.isLast\)/)
  assert.match(view, /WorkspaceBreadcrumbs/)
  assert.match(view, /expandTo\(path, \{ includeLast: !isLast \}\)/)
  assert.match(workspace, /export async function expandTo/)
})

test('标签溢出时有左右滚动按钮，激活标签始终滚到可见', async () => {
  const tabs = await read('components/EditorTabs.vue')
  assert.match(tabs, /wb-tabs-scroll/)
  assert.match(tabs, /overflowing/)
  assert.match(tabs, /:disabled="atStart"/)
  assert.match(tabs, /:disabled="atEnd"/)
  assert.match(tabs, /revealActive/)
  assert.match(tabs, /el\.scrollLeft = left/)
  assert.match(tabs, /el\.scrollLeft = right - el\.clientWidth/)
})

test('文件类型图标按扩展名给形状与颜色，不引入图标字体', async () => {
  const icons = await read('components/icons/fileIcons.js')
  const renderer = await read('components/icons/FileIcon.vue')

  assert.match(icons, /export const FILE_SHAPES/)
  assert.match(icons, /export const fileIconFor/)
  for (const ext of ['go', 'js', 'mjs', 'ts', 'json', 'md', 'css', 'scss', 'html', 'py', 'java', 'yml']) {
    assert.match(icons, new RegExp(`\\b${ext}:`), `fileIcons.js 必须给 .${ext} 配色`)
  }
  assert.match(renderer, /viewBox="0 0 16 16"/)
  assert.match(renderer, /stroke="currentColor"/)
  assert.equal(
    /@font-face|\.ttf|\.woff|codicon|seti/i.test(stripComments(icons) + stripComments(renderer)),
    false,
    '不得引入图标字体或 seti 主题包',
  )
})

test('深色主题下滚动条是深色的：thumb 走主题变量', async () => {
  const css = await read('styles/workbench.css')
  for (const selector of ['wb-tree-viewport', 'wb-tabs', 'vsc-page']) {
    assert.match(css, new RegExp(`\\.${selector}::-webkit-scrollbar`), `必须定制 ${selector} 的滚动条`)
  }
  // 三个选择器写在同一条规则里，所以用 [\s\S]*? 跨过逗号找声明块。
  const thumb = /\.wb-tree-viewport::-webkit-scrollbar-thumb[\s\S]*?\{([^}]*)\}/.exec(css)
  assert.ok(thumb, '必须定义 thumb')
  assert.match(thumb[1], /background:\s*var\(--vsc-list-hover\)/)
  const hover = /\.wb-tree-viewport::-webkit-scrollbar-thumb:hover[\s\S]*?\{([^}]*)\}/.exec(css)
  assert.ok(hover, '必须定义 thumb hover')
  assert.match(hover[1], /background:\s*var\(--vsc-tab-inactive-fg\)/)
  const track = /\.wb-tree-viewport::-webkit-scrollbar-track[\s\S]*?\{([^}]*)\}/.exec(css)
  assert.ok(track, '必须定义 track')
  assert.match(track[1], /background:\s*transparent/)
  const width = /\.wb-tree-viewport::-webkit-scrollbar,[\s\S]*?\{([^}]*)\}/.exec(css)
  assert.ok(width, '必须定义滚动条宽度')
  assert.match(width[1], /width:\s*10px/)
})

test('编辑器空态是图标 + 两行文字 + 快捷键提示', async () => {
  const view = await read('views/WorkbenchView.vue')
  assert.match(view, /尚未打开文件/)
  assert.match(view, /Ctrl\+P 快速打开 · 从左侧资源管理器选择文件/)
  assert.match(view, /wb-empty-title/)
  assert.match(view, /wb-empty-hint/)
})

test('状态栏的行列与缩进可点击，编码保持只读', async () => {
  const bar = await read('components/EditorStatusBar.vue')
  assert.match(bar, /emit\('goto-line', line\)/)
  assert.match(bar, /emit\('cycle-indent'\)/)
  assert.match(bar, /wb-status-clickable/)
  assert.match(bar, /props\.indentLabel/)
  // 编码只读：没有按钮包裹。
  const utf8Line = bar.split('\n').find((line) => line.includes('UTF-8')) || ''
  assert.equal(/button/.test(utf8Line), false, '编码不得做成可点击项')
})

test('快速打开只在已加载节点里匹配，不新增后端接口', async () => {
  const quick = await read('composables/useQuickOpen.js')
  const panel = await read('components/QuickOpenPanel.vue')
  const view = await read('views/WorkbenchView.vue')

  assert.match(quick, /export function scorePath/)
  assert.match(quick, /getRows/)
  assert.equal(/\bfetch\(/.test(quick), false, '快速打开不得发请求')
  assert.match(panel, /class="wb-quickopen"/)
  assert.match(view, /QuickOpenPanel/)
  assert.match(view, /useQuickOpen/)
})

test('看板与设置页不再有圆角和阴影，标题改成设置分组样式', async () => {
  const layout = await read('styles/vscode-layout.css')
  const cards = /\.vsc-page \.card,\s*\.vsc-page \.stat-card,[\s\S]*?\n\}/.exec(layout)
  assert.ok(cards, '必须定义 .vsc-page 下的卡片扁平化规则')
  assert.match(cards[0], /border:\s*1px solid var\(--vsc-border\)/)
  assert.match(cards[0], /border-radius:\s*0/)
  assert.match(cards[0], /background:\s*var\(--vsc-editor-bg\)/)

  const page = /\.vsc-page\s*\{([^}]*)\}/.exec(layout)
  assert.ok(page, '必须定义 .vsc-page')
  assert.match(page[1], /background:\s*var\(--vsc-editor-bg\)/)
  assert.equal(/--theme-bg/.test(page[1]), false, '页面底色不得再是 --theme-bg')

  const head = /\.vsc-page \.card-head\s*\{([^}]*)\}/.exec(layout)
  assert.ok(head, '必须定义 .vsc-page .card-head')
  assert.match(head[1], /border-bottom:\s*1px solid var\(--vsc-border\)/)

  const title = /\.vsc-page \.card-title\s*\{([^}]*)\}/.exec(layout)
  assert.ok(title, '必须定义 .vsc-page .card-title')
  assert.match(title[1], /font-size:\s*13px/)
  assert.match(title[1], /color:\s*var\(--vsc-sidebar-fg\)/)

  // theme.css 的 --theme-* 变量体系必须保留。
  const main = await read('main.js')
  assert.match(main, /styles\/theme\.css/)
})
