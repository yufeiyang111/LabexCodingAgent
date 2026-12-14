// 工作台结构约束：侧边栏第三页、轮询边界、Monaco 本地打包、状态栏与手写虚拟滚动。
//
// 这些断言读源码而不是挂载组件：node --test 不带 DOM，.vue 也无法直接 import。
// 约束本身是契约（离线可用、CSP default-src 'self'、不引入第三方虚拟列表），
// 组件重写时必须继续满足。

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

const WORKBENCH_FILES = [
  'views/WorkbenchView.vue',
  'components/FileTree.vue',
  'components/FileTreeRow.vue',
  'components/EditorTabs.vue',
  'components/MonacoHost.vue',
  'components/EditorStatusBar.vue',
  'components/TreeContextMenu.vue',
  'components/TabContextMenu.vue',
  'components/ExplorerToolbar.vue',
  'components/WorkbenchEditorPane.vue',
  'components/QuickOpenPanel.vue',
  'components/CommandPalette.vue',
  'components/ConfirmDialog.vue',
  'components/SearchPanel.vue',
  'components/WorkbenchSidebarTabs.vue',
  'components/WorkspaceBreadcrumbs.vue',
  'components/WorkbenchEmpty.vue',
  'components/WorkbenchSidebarHeader.vue',
  'components/WorkspacePicker.vue',
  'components/WorkspaceListRow.vue',
  'components/WorkspaceSection.vue',
  'components/MenuBar.vue',
  'components/OpenFolderDialog.vue',
  'components/AboutPanel.vue',
  'components/AccountAuthForm.vue',
  'components/AccountModal.vue',
  'components/AccountPanel.vue',
  'components/icons/icons.js',
  'components/icons/AppIcon.vue',
  'components/icons/BrandMark.vue',
  'components/icons/OAuthProviderIcon.vue',
  'components/icons/FileIcon.vue',
  'components/icons/FolderIcon.vue',
  'components/icons/WorkspaceKindIcon.vue',
  'components/icons/setiIcon.js',
  'components/icons/setiGlyphs.js',
  'composables/useWorkspace.js',
  'composables/useEditor.js',
  'composables/useEditorPrefs.js',
  'composables/useEditorSave.js',
  'composables/useEditorIO.js',
  'composables/useMonacoModels.js',
  'composables/useTreeKeyboard.js',
  'composables/useTreeSelection.js',
  'composables/useTreeContextMenu.js',
  'composables/useTabContextMenu.js',
  'composables/useExplorerActions.js',
  'composables/useWorkbenchMenus.js',
  'composables/workspacePaths.js',
  'composables/useWorkbenchShortcuts.js',
  'composables/useWorkbenchEmpty.js',
  'composables/useQuickOpen.js',
  'composables/useCommandPalette.js',
  'composables/useMenuItems.js',
  'composables/useMenuBar.js',
  'composables/useMenuActions.js',
  'composables/useOpenFolder.js',
  'composables/useAccount.js',
  'composables/useAccountOAuth.js',
  'composables/useCloudProjects.js',
  'composables/useWorkspacePicker.js',
  'composables/useWorkspaceFilter.js',
  'composables/useWorkspaceSelection.js',
  'composables/labels.js',
  'composables/useIconTheme.js',
  'composables/uiZoom.js',
  'composables/workbenchBridge.js',
  'composables/monacoSetup.js',
  'composables/languages.js',
  'composables/useSidebarWidth.js',
  'composables/useSidebarPanel.js',
  'composables/useWorkspaceSearch.js',
  'composables/useActivityBar.js',
  'composables/useWorkbenchSession.js',
  'composables/statusSlot.js',
  'constants.js',
  'styles/workbench.css',
  'styles/vscode-tokens.css',
  'styles/vscode-layout.css',
  'styles/vscode-dashboard.css',
  'styles/vscode-editor.css',
  'styles/vscode-empty.css',
  'styles/vscode-explorer.css',
  'styles/vscode-search.css',
  'styles/vscode-motion.css',
  'styles/vscode-menu.css',
  'styles/vscode-menubar.css',
  'styles/vscode-picker.css',
  'styles/vscode-dialog.css',
  'styles/vscode-icons.css',
]

test('侧边栏在看板与设置之间加入工作台，hash 路由接受 #workbench', async () => {
  const app = await read('App.vue')
  const order = [
    ...app.matchAll(/\{\s*id:\s*'([a-z]+)',\s*label:\s*'([^']+)'(?:,\s*icon:\s*'([a-zA-Z]+)')?\s*\}/g),
  ].map((m) => m[1])
  assert.deepEqual(order, ['dashboard', 'workbench', 'settings'])
  assert.match(app, /import WorkbenchView from '\.\/views\/WorkbenchView\.vue'/)
  assert.match(app, /current === 'workbench'/)
})

test('工作台轮询只在可见时进行，页面隐藏与卸载时停止', async () => {
  const view = await read('views/WorkbenchView.vue')
  assert.match(view, /WORKSPACE_POLL_MS/)
  assert.match(view, /setInterval/)
  assert.match(view, /clearInterval/)
  assert.match(view, /onBeforeUnmount|onUnmounted/)
  assert.match(view, /visibilitychange/)
  assert.match(view, /document\.hidden/)
  assert.match(view, /refreshExpanded/)
  assert.match(view, /pollActiveFile/)
})

test('工作台把编辑、切换、关闭与保存接到编辑器状态层', async () => {
  const view = await read('views/WorkbenchView.vue')
  // 编辑器区（标签条 / 面包屑 / Monaco / 空态 / 快速打开）拆到 WorkbenchEditorPane.vue；
  // 状态层调用跟着渲染一起搬过去，WorkbenchView 只保留页面级的 openFile / 保存刷盘。
  const pane = await read('components/WorkbenchEditorPane.vue')
  const editor = `${view}\n${pane}`
  for (const fn of [
    'openFile',
    'activateTab',
    'closeTab',
    'updateContent',
    'saveActive',
    'saveAllDirty',
    'toggleDir',
  ]) {
    assert.match(editor, new RegExp(`\\b${fn}\\b`), `工作台必须使用 ${fn}`)
  }
  // 项目切换拆到了 useWorkspaceSelection.js（WorkbenchView 要守 400 行门禁）。
  const selection = await read('composables/useWorkspaceSelection.js')
  assert.match(selection, /\bselectProject\b/)
  assert.match(view, /useWorkspaceSelection/)
  assert.match(pane, /EditorTabs/)
  assert.match(view, /FileTree/)
  assert.match(pane, /MonacoHost/)
  assert.match(view, /EditorStatusBar/)
})

test('关窗口时先在 pagehide 刷脏文件，beforeunload 的 keepalive 只做兜底', async () => {
  const view = await read('views/WorkbenchView.vue')
  const pane = await read('components/WorkbenchEditorPane.vue')
  assert.match(view, /addEventListener\('pagehide'/)
  assert.match(view, /addEventListener\('beforeunload'/)
  assert.match(view, /removeEventListener\('pagehide'/)
  assert.match(view, /removeEventListener\('beforeunload'/)
  // pagehide 走正常请求（会话 cookie 还在），beforeunload 才用 keepalive。
  const pageHide = view.slice(view.indexOf('flushOnPageHide ='), view.indexOf('flushOnBeforeUnload ='))
  assert.match(pageHide, /saveAllDirty\(\)/)
  const beforeUnload = view.slice(view.indexOf('flushOnBeforeUnload ='))
  assert.match(beforeUnload, /saveAllDirty\(\{ unload: true \}\)/)
  // 编辑器失焦立即保存：MonacoHost 在编辑器区里。
  assert.match(pane, /@blur="saveActive"/, '编辑器失焦必须立即保存')
})

test('Monaco 走本地实例与真实 worker 文件，不走 CDN loader 或 blob worker', async () => {
  const host = await read('components/MonacoHost.vue')
  const setup = await read('composables/monacoSetup.js')
  assert.match(host, /from '\.\.\/composables\/monacoSetup\.js'/)

  for (const [name, text] of [
    ['MonacoHost.vue', host],
    ['monacoSetup.js', setup],
  ]) {
    assert.equal(/jsdelivr|unpkg|cdnjs/i.test(text), false, `${name} 不得引用 CDN`)
    assert.equal(/loader\.config/.test(text), false, `${name} 不得走默认 CDN loader`)
    assert.equal(/createObjectURL/.test(text), false, `${name} 不得用 blob worker`)
    assert.equal(/blob:/.test(text), false, `${name} 不得引用 blob URL`)
  }

  const workerImports = [...setup.matchAll(/from '([^']+\?worker)'/g)].map((m) => m[1])
  assert.ok(workerImports.length >= 1, 'monacoSetup 必须用 ?worker 导入 worker')
  for (const spec of workerImports) {
    assert.match(spec, /^monaco-editor\/(editor|language)\//, `worker 必须来自本地包：${spec}`)
  }
  assert.match(setup, /self\.MonacoEnvironment/)
})

test('Monaco 挂载组件不发请求、不落持久存储，卸载时释放编辑器', async () => {
  const host = await read('components/MonacoHost.vue')
  assert.match(host, /monaco\.editor\.create/)
  assert.match(host, /dispose\(\)/)
  assert.equal(/\bfetch\(/.test(host), false, 'MonacoHost 不自己发请求')
  assert.equal(/localStorage|sessionStorage|indexedDB/.test(host), false)
})

test('状态栏展示光标行列、编码、文件大小与脏标记', async () => {
  const bar = await read('components/EditorStatusBar.vue')
  assert.match(bar, /cursor\.line/)
  assert.match(bar, /cursor\.column/)
  assert.match(bar, /UTF-8/)
  assert.match(bar, /formatBytes/)
  assert.match(bar, /dirty/)
})

test('文件树虚拟滚动手写，不引入第三方虚拟列表', async () => {
  const tree = await read('components/FileTree.vue')
  const imports = [...tree.matchAll(/from '([^']+)'/g)].map((m) => m[1])
  assert.ok(imports.length > 0)
  for (const spec of imports) {
    assert.ok(
      spec === 'vue' || spec.startsWith('.'),
      `FileTree 只能依赖 vue 与本地模块，实际：${spec}`,
    )
  }
  assert.match(tree, /ROW_HEIGHT/)
  assert.match(tree, /OVERSCAN/)
  assert.match(tree, /scrollTop/)
})

test('工作台样式文件存在并由入口引入', async () => {
  const css = await read('styles/workbench.css')
  for (const cls of ['.wb-tree-row', '.wb-tab', '.wb-status', '.wb-editor', '.wb-main']) {
    assert.ok(css.includes(cls), `workbench.css 必须定义 ${cls}`)
  }
  const main = await read('main.js')
  assert.match(main, /styles\/workbench\.css/)
})

test('工作台新增文件均不超过 400 行', async () => {
  for (const rel of WORKBENCH_FILES) {
    const text = await read(rel)
    const lines = text.split('\n').length
    assert.ok(lines <= 400, `${rel} 行数 ${lines} 超过 400`)
  }
})

// ===== VS Code 视觉重构 =====

test('Activity Bar 用三个内联 SVG 图标；图标字体只允许 Seti，不允许 codicon', async () => {
  const app = await read('App.vue')
  const icons = await read('components/icons/icons.js')
  const renderer = await read('components/icons/AppIcon.vue')

  for (const name of ['dashboard', 'workbench', 'settings']) {
    assert.match(icons, new RegExp(`\\b${name}:`), `icons.js 必须导出 ${name}`)
  }
  const pageIcons = [...app.matchAll(/icon:\s*'([a-zA-Z]+)'/g)].map((m) => m[1])
  assert.deepEqual(pageIcons, ['dashboard', 'workbench', 'settings'])
  assert.match(app, /AppIcon/)
  assert.match(app, /vsc-activity-item/)
  assert.match(app, /is-active/)

  assert.match(renderer, /viewBox="0 0 16 16"/, '图标必须是 16x16')
  assert.match(renderer, /stroke="currentColor"/, '图标颜色必须跟随文字颜色')

  // 这条断言原本是「不得引入图标字体」，前提是「手画 SVG 更划算」。
  // 第三轮改成官方 Seti 图标字体后判据换成了：字体必须是同源的 Seti，
  // 不许出现 codicon（那是另一套图标字体），也不许从外联地址加载。
  // 细节在 file-icons.test.mjs。
  assert.equal(/codicon/i.test(renderer + icons + app), false, '不得引入 codicon')
  const iconCss = await read('styles/vscode-icons.css')
  const face = /@font-face\s*\{([^}]*)\}/.exec(iconCss)
  assert.ok(face, 'Seti 字体必须在 vscode-icons.css 里声明')
  assert.match(face[1], /seti\.woff/)
  assert.equal(/https?:/.test(face[1]), false, '字体不得从外联地址加载')
})

test('Side Bar 宽度可拖拽并持久化到 localStorage', async () => {
  const view = await read('views/WorkbenchView.vue')
  const width = await read('composables/useSidebarWidth.js')
  assert.match(width, /labex-workbench-sidebar-width/)
  assert.match(width, /\b170\b/)
  assert.match(width, /\b600\b/)
  assert.match(width, /\b300\b/)
  assert.match(view, /useSidebarWidth/)
  assert.match(view, /mousedown/)
  assert.match(view, /mousemove/)
  assert.match(view, /mouseup/)
})

test('文件树行高 22，视口高度由 ResizeObserver 动态读取', async () => {
  const tree = await read('components/FileTree.vue')
  assert.match(tree, /ROW_HEIGHT\s*=\s*22\b/)
  assert.equal(/VIEWPORT_HEIGHT/.test(tree), false, '写死的视口高度必须删除')
  assert.match(tree, /ResizeObserver/)
  assert.match(tree, /clientHeight/)
})

test('Monaco 主题与外壳一致：defineTheme labex-dark / labex-light', async () => {
  const setup = await read('composables/monacoSetup.js')
  const host = await read('components/MonacoHost.vue')
  const prefs = await read('composables/useEditorPrefs.js')
  assert.match(setup, /export const THEME_DARK = 'labex-dark'/)
  assert.match(setup, /export const THEME_LIGHT = 'labex-light'/)
  assert.match(setup, /monaco\.editor\.defineTheme\(THEME_DARK/)
  assert.match(setup, /monaco\.editor\.defineTheme\(THEME_LIGHT/)
  assert.match(setup, /'editor\.background'/)
  assert.match(host, /THEME_DARK/)
  assert.match(host, /THEME_LIGHT/)
  assert.equal(/theme:\s*'vs(-dark)?'/.test(host), false, 'MonacoHost 不得再直接用内置主题')
  assert.match(host, /fontFamily/)
  assert.match(host, /Consolas/)
  assert.match(host, /fontSize:\s*uiEditorPrefs\.fontSize/)
  assert.match(prefs, /EDITOR_FONT_SIZE_DEFAULT = 14/)
})

test('编辑器状态栏通过 Teleport 进入通栏状态栏', async () => {
  const view = await read('views/WorkbenchView.vue')
  const app = await read('App.vue')
  const slot = await read('composables/statusSlot.js')
  assert.match(view, /<Teleport/)
  assert.match(view, /statusSlotEl/)
  assert.match(slot, /statusSlotEl/)
  assert.match(app, /vsc-statusbar/)
  assert.match(app, /vsc-statusbar-slot/)
  // 插槽宿主必须是常驻元素：跟着 current 卸载的话，Teleport 目标会指向已卸载的节点，
  // 从工作台切到看板再切回来时静默失败。只有宿主里面的内容才用 v-if。
  const hostLine = app.split('\n').find((line) => line.includes('vsc-statusbar-slot')) || ''
  assert.match(hostLine, /:ref="setStatusSlot"/)
  assert.equal(/v-if|v-else|v-show/.test(hostLine), false, '插槽宿主不得随页面切换消失')
})

test('「加载更多」是树里的一行，按目录各自渲染', async () => {
  const tree = await read('components/FileTree.vue')
  const row = await read('components/FileTreeRow.vue')
  const workspace = await read('composables/useWorkspace.js')

  // 旧实现只看末行的父目录：根目录（空串）与夹在中间的大目录永远拿不到按钮。
  assert.equal(/morePath/.test(tree), false, '不得再用 morePath 判断末行父目录')
  assert.equal(/class="wb-tree-more"/.test(tree), false, '树底部不得再有独立的加载更多按钮')
  // more 行由 visibleRows 按目录插入。
  assert.match(workspace, /kind: 'more'/)
  assert.match(workspace, /name: '加载更多'/)
  // 行组件识别 more 行并渲染成整行按钮。
  assert.match(row, /props\.row\.kind === 'more'/)
  // 键盘落在 more 行上时 Enter 触发续拉，而不是当文件打开。
  assert.match(tree, /row\.kind === 'more'/)
  assert.match(tree, /loadMore/)
})
