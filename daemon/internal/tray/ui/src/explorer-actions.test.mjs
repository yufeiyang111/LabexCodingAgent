// 资源管理器本轮补齐的行为契约：空树右键、根目录菜单、三种复制路径、
// 新建落在哪个目录、折叠全部保留缓存。
//
// 读源码 + 直接驱动纯函数：node --test 不带 DOM，.vue 无法 import。

import assert from 'node:assert/strict'
import test from 'node:test'
import { readFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import {
  absolutePathOf,
  basenameOf,
  copyTextFor,
  parentPathOf,
  separatorOf,
} from './composables/workspacePaths.js'
import { createDirFor } from './composables/useExplorerActions.js'

const srcRoot = path.dirname(fileURLToPath(import.meta.url))
const read = (rel) => readFile(path.join(srcRoot, rel), 'utf8')

test('空白处右键的 target 是工作区根，带 isRoot', async () => {
  const menu = await read('composables/useTreeContextMenu.js')
  const tree = await read('components/FileTree.vue')

  // 视口上挂 contextmenu，行上的处理器 stopPropagation 之后才交出去。
  assert.match(tree, /@contextmenu="onViewportContextMenu"/)
  assert.match(tree, /event\.stopPropagation\(\)/)
  // row 为空 → path '' + isRoot: true。
  assert.match(menu, /state\.target = row\s*\?[\s\S]{0,200}isRoot: true/)
  assert.match(menu, /isRoot: false/)
})

test('根目录上不渲染重命名与删除', async () => {
  const component = await read('components/TreeContextMenu.vue')
  // 只看模板：注释里也写着这几个词，按 <button 切分前先截到 <template> 之后。
  const template = component.slice(component.indexOf('<template>'))
  const buttons = template.split('<button')
  // 带 isRoot 守卫的必须正好是重命名与删除这两项。
  const guarded = buttons.filter((chunk) => chunk.includes('!props.state.target.isRoot'))
  assert.equal(guarded.length, 2, '只有重命名与删除带 isRoot 守卫')
  assert.ok(guarded.some((chunk) => chunk.includes('重命名')))
  assert.ok(guarded.some((chunk) => chunk.includes('删除')))
  // 新建与复制在根目录上仍然渲染（复制三项由 v-for 渲染，标签在 composable 里）。
  for (const label of ['新建文件', '新建文件夹', '在资源管理器中显示', '折叠全部']) {
    const chunk = buttons.find((part) => part.includes(label))
    assert.ok(chunk, `菜单必须包含「${label}」`)
    assert.equal(chunk.includes('isRoot'), false, `「${label}」不得被 isRoot 挡掉`)
  }
  const copyChunk = buttons.find((part) => part.includes("emit('copy', item.mode)"))
  assert.ok(copyChunk, '三种复制必须渲染')
  assert.equal(copyChunk.includes('isRoot'), false, '复制不得被 isRoot 挡掉')
})

test('三种复制路径的输出正确，Windows 分隔符跟着根走', () => {
  // 相对路径固定用正斜杠（后端契约）。
  assert.equal(copyTextFor('relative', { path: 'src/main.go' }), 'src/main.go')

  // 绝对路径：根的分隔符决定拼法。
  assert.equal(separatorOf('D:\\work'), '\\')
  assert.equal(separatorOf('/home/alice/work'), '/')
  assert.equal(
    copyTextFor('absolute', { path: 'src/main.go', rootPath: 'D:\\work' }),
    'D:\\work\\src\\main.go',
  )
  assert.equal(
    copyTextFor('absolute', { path: 'src/main.go', rootPath: '/home/alice/work' }),
    '/home/alice/work/src/main.go',
  )
  // 根自身就是工作区路径，不再多拼一个分隔符。
  assert.equal(copyTextFor('absolute', { path: '', rootPath: 'D:\\work' }), 'D:\\work')
  assert.equal(copyTextFor('absolute', { path: '', rootPath: 'D:\\work\\' }), 'D:\\work\\')

  // 文件名：末段；根用工作区名。
  assert.equal(copyTextFor('name', { path: 'src/main.go' }), 'main.go')
  assert.equal(copyTextFor('name', { path: '', workspaceName: 'workA' }), 'workA')
  assert.equal(basenameOf('src/deep/file.txt'), 'file.txt')
  assert.equal(basenameOf(''), '')
})

test('菜单里三种复制依次排列，中间不加分隔线', async () => {
  const menu = await read('composables/useTreeContextMenu.js')
  const component = await read('components/TreeContextMenu.vue')

  assert.match(menu, /export const COPY_MODES = \[/)
  const modes = [...menu.matchAll(/mode: '(relative|absolute|name)'/g)].map((m) => m[1])
  assert.deepEqual(modes, ['relative', 'absolute', 'name'])
  // 三项由同一个 v-for 渲染，所以之间不可能夹分隔线。
  assert.match(component, /v-for="item in COPY_MODES"/)
  assert.match(component, /@click="emit\('copy', item\.mode\)"/)
})

test('新建落在选中目录下：选中文件时进父目录，无焦点时进根', () => {
  assert.equal(createDirFor({ path: 'src', isDir: true }), 'src')
  assert.equal(createDirFor({ path: 'src/main.go', isDir: false }), 'src')
  assert.equal(createDirFor(null), '')
  assert.equal(parentPathOf('src/main.go'), 'src')
  assert.equal(parentPathOf('main.go'), '')
})

test('collapseAll 清空 expanded 但保留 nodes 缓存', async () => {
  const workspace = await read('composables/useWorkspace.js')
  assert.match(workspace, /export function collapseAll\(\)/)
  // 函数体里只动 expanded，不碰 nodes，也不发请求。
  const body = workspace.slice(
    workspace.indexOf('export function collapseAll()'),
    workspace.indexOf('export function loadMore'),
  )
  assert.match(body, /state\.expanded = \{\}/)
  assert.equal(/state\.nodes/.test(body), false, 'collapseAll 不得清 nodes 缓存')
  assert.equal(/loadDir|fetch/.test(body), false, 'collapseAll 不得重新请求')
})

test('空树提示不是树行：不进 visibleRows，不参与键盘导航', async () => {
  const tree = await read('components/FileTree.vue')
  const workspace = await read('composables/useWorkspace.js')

  assert.match(tree, /class="wb-tree-empty"/)
  assert.match(tree, /此文件夹为空/)
  assert.match(tree, /右键新建文件或文件夹/)
  // 提示只在根目录已加载且没有条目时出现，且不是 FileTreeRow。
  assert.match(tree, /showEmptyHint/)
  // 提示是 v-else-if 分支，与虚拟滚动的行容器平级，不插进行里。
  assert.match(tree, /v-else-if="showEmptyHint"/)
  assert.equal(/visibleRows\.value\.push/.test(tree), false, 'FileTree 不得往 visibleRows 里塞行')
  assert.equal(/此文件夹为空/.test(workspace), false, 'visibleRows 不得插入空态行')
})

test('工具栏四个按钮与两个新建入口', async () => {
  const toolbar = await read('components/ExplorerToolbar.vue')
  for (const label of ['新建文件', '新建文件夹', '折叠全部', '刷新']) {
    assert.ok(toolbar.includes(`title="${label}"`), `工具栏必须有「${label}」`)
  }
  assert.match(toolbar, /wb-explorer-toolbar/)
  assert.match(toolbar, /wb-tool-btn/)
  // 新建走菜单的内联输入行，不新开对话框。
  assert.match(toolbar, /emit\('new-file'\)/)
  assert.match(toolbar, /emit\('new-folder'\)/)
})

test('工具栏新建必须把菜单打开并给出位置，否则内联输入行不渲染', async () => {
  const actions = await read('composables/useExplorerActions.js')
  const startCreate = actions.slice(
    actions.indexOf('const startCreate ='),
    actions.indexOf('const startNewFile ='),
  )
  // 菜单本体只在 state.open 为真时渲染：把它置 false 会让按钮点了没反应
  // （本轮实机验收时确实踩到过）。
  assert.match(startCreate, /menu\.state\.open = true/)
  assert.equal(/menu\.state\.open = false/.test(startCreate), false, '不得在新建时关掉菜单')
  // 工具栏按钮没有鼠标坐标，位置由 getAnchor 给。
  assert.match(startCreate, /const anchor = \(getAnchor && getAnchor\(\)\)/)
  assert.match(startCreate, /menu\.state\.x = anchor\.x/)
  assert.match(startCreate, /menu\.state\.y = anchor\.y/)
})
