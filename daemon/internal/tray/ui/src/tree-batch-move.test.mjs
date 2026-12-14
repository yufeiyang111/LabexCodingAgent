// 批次 C 契约：文件树多选（Ctrl/Shift）、批量删除（ConfirmDialog + 失败汇总）与拖拽移动。

import assert from 'node:assert/strict'
import test from 'node:test'
import { readFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { installGlobals, makeJSONResponse } from './test_helpers.mjs'
import { acceptConfirm, cancelConfirm, confirmDialog } from './composables/useMenuActions.js'
import { setSessionState } from './composables/useSession.js'
import { useTreeContextMenu } from './composables/useTreeContextMenu.js'
import {
  clearSelection,
  dropSelected,
  isPathSelected,
  renameSelected,
  selectedCount,
  selectedPaths,
  selectRange,
  selectSingle,
  sortPathsForDelete,
  toggleSelect,
} from './composables/useTreeSelection.js'
import { movePath } from './composables/useEditorIO.js'
import { useWorkbenchMenus } from './composables/useWorkbenchMenus.js'
import { uiEditor } from './composables/useEditor.js'

const srcRoot = path.dirname(fileURLToPath(import.meta.url))
const read = (rel) => readFile(path.join(srcRoot, rel), 'utf8')
const stripComments = (text) =>
  text.replace(/\/\*[\s\S]*?\*\//g, '').replace(/^\s*\/\/.*$/gm, '')

test('C1: 单选、Ctrl+点击切换、Shift+点击区间选跳过 more 行、改名与删除同步', () => {
  const rows = [
    { path: 'a.txt', kind: 'row' },
    { path: 'dir', isDir: true, kind: 'row' },
    { path: 'dir/b.txt', kind: 'row' },
    { path: 'dir', kind: 'more' },
    { path: 'c.txt', kind: 'row' },
  ]
  clearSelection()
  selectSingle('a.txt')
  assert.deepEqual(selectedPaths(rows), ['a.txt'])

  // Ctrl+点击切换 dir/b.txt 与取消 a.txt
  toggleSelect('dir/b.txt')
  assert.equal(isPathSelected('a.txt'), true)
  assert.equal(isPathSelected('dir/b.txt'), true)
  toggleSelect('a.txt')
  assert.equal(isPathSelected('a.txt'), false)

  // anchor 现在是 dir/b.txt；Shift+点击 c.txt 选到末尾并跳过 more 行
  selectRange('c.txt', rows)
  assert.deepEqual(selectedPaths(rows), ['dir/b.txt', 'c.txt'])

  // 再从同一 anchor Shift+点击 a.txt 反向选区间
  selectRange('a.txt', rows)
  assert.deepEqual(selectedPaths(rows), ['a.txt', 'dir', 'dir/b.txt'])

  renameSelected('dir', 'lib')
  assert.equal(isPathSelected('lib'), true)
  assert.equal(isPathSelected('lib/b.txt'), true)
  assert.equal(isPathSelected('dir'), false)

  dropSelected('lib')
  assert.deepEqual(selectedPaths(rows), ['a.txt'])
  assert.equal(selectedCount(), 1)
})

test('C2: 批量删除走 ConfirmDialog + askConfirm，深→浅逐个删并汇总失败项', async () => {
  setSessionState('ready', ['workspace-read', 'workspace-write'])
  const deletes = []
  installGlobals({
    fetchImpl: async (url, init) => {
      if (url === '/api/workspace/delete') {
        const body = JSON.parse(init.body)
        deletes.push(body.path)
        if (body.path === 'dir') {
          return makeJSONResponse(409, { code: 'dir_not_empty', message: '目录非空' })
        }
        return makeJSONResponse(200, { path: body.path })
      }
      return makeJSONResponse(200, { entries: [], nextOffset: 0, hasMore: false })
    },
  })

  // sortPathsForDelete 确保深路径优先
  assert.deepEqual(sortPathsForDelete(['dir', 'dir/a.txt', 'b.txt']), ['dir/a.txt', 'b.txt', 'dir'])

  clearSelection()
  selectSingle('dir')
  toggleSelect('dir/a.txt')
  toggleSelect('b.txt')

  const dropped = []
  let batchSummary = null
  const menu = useTreeContextMenu({
    getProjectId: () => 42,
    getRootPath: () => 'D:\\work',
    getWorkspaceName: () => 'work',
    getSelectedPaths: () => selectedPaths(),
    onDeleted: (path) => dropped.push(path),
    onBatchDeleted: (summary) => {
      batchSummary = summary
    },
  })

  menu.openAt({ clientX: 10, clientY: 20, preventDefault() {} }, { path: 'dir', name: 'dir', isDir: true })
  assert.equal(menu.state.selectedCount, 3)

  // 多选点删除时关闭右键菜单并拉起 ConfirmDialog
  menu.startMode('delete')
  assert.equal(menu.state.open, false)
  assert.equal(confirmDialog.open, true)
  assert.match(confirmDialog.message, /3 个项目/)

  await acceptConfirm()
  assert.deepEqual(deletes, ['dir/a.txt', 'b.txt', 'dir'])
  assert.deepEqual(dropped, ['dir/a.txt', 'b.txt'])
  assert.equal(batchSummary.deleted.length, 2)
  assert.equal(batchSummary.failures.length, 1)
  assert.equal(batchSummary.failures[0].path, 'dir')
  assert.match(batchSummary.failures[0].message, /目录非空/)

  cancelConfirm()
})

test('C3: movePath 与 useWorkbenchMenus.moveInTree 先弹确认框，确认后才 POST /api/workspace/move', async () => {
  setSessionState('ready', ['workspace-read', 'workspace-write'])
  const calls = []
  installGlobals({
    fetchImpl: async (url, init) => {
      calls.push({ url, body: init && init.body ? JSON.parse(init.body) : null })
      if (url === '/api/workspace/move') {
        return makeJSONResponse(200, { path: 'dest/a.txt' })
      }
      return makeJSONResponse(200, { entries: [], nextOffset: 0, hasMore: false })
    },
  })

  const direct = await movePath({ projectId: 7, from: 'a.txt', to: 'dest' })
  assert.equal(direct.resp.ok, true)
  assert.deepEqual(calls[0], {
    url: '/api/workspace/move',
    body: { projectId: 7, from: 'a.txt', to: 'dest' },
  })
  calls.length = 0

  const menus = useWorkbenchMenus({
    getProjectId: () => 7,
    getRootPath: () => 'D:\\work',
    getWorkspaceName: () => 'work',
  })
  // 拖拽落点触发 moveInTree 后不得立刻修改磁盘，必须先弹 ConfirmDialog。
  assert.equal(menus.moveInTree({ from: 'a.txt', to: 'dest' }), true)
  assert.equal(confirmDialog.open, true)
  assert.equal(confirmDialog.title, '确认移动')
  assert.match(confirmDialog.message, /a\.txt.*dest/)
  assert.equal(calls.length, 0, '未确认前不得发 move 请求')

  // 取消后不产生改动
  cancelConfirm()
  assert.equal(confirmDialog.open, false)
  assert.equal(calls.length, 0)

  // 二次触发并点击确认后真正移动并刷新状态
  menus.moveInTree({ from: 'a.txt', to: 'dest' })
  await acceptConfirm()
  assert.equal(calls[0].url, '/api/workspace/move')
  assert.deepEqual(calls[0].body, { projectId: 7, from: 'a.txt', to: 'dest' })
  assert.match(uiEditor.statusMessage, /已移动到 dest\/a\.txt/)
})

test('C4: 右键菜单单选删除与重命名必须经过 ConfirmDialog 确认才落盘', async () => {
  setSessionState('ready', ['workspace-read', 'workspace-write'])
  const calls = []
  installGlobals({
    fetchImpl: async (url, init) => {
      calls.push({ url, body: init && init.body ? JSON.parse(init.body) : null })
      return makeJSONResponse(200, { path: (init && init.body && JSON.parse(init.body).to) || 'ok' })
    },
  })

  const renamed = []
  const deleted = []
  const menu = useTreeContextMenu({
    getProjectId: () => 11,
    getRootPath: () => 'D:\\work',
    getWorkspaceName: () => 'work',
    getSelectedPaths: () => ['old.txt'],
    onRenamed: (from, to) => renamed.push([from, to]),
    onDeleted: (p) => deleted.push(p),
  })

  // 1. 重命名输入回车提交 -> 必须弹确认框，取消不改，确认才改
  menu.openAt({ clientX: 10, clientY: 10, preventDefault() {} }, { path: 'old.txt', name: 'old.txt', isDir: false })
  menu.startMode('rename')
  menu.state.draft = 'new.txt'
  await menu.submit()
  assert.equal(menu.state.open, false)
  assert.equal(confirmDialog.open, true)
  assert.equal(confirmDialog.title, '确认重命名')
  assert.match(confirmDialog.message, /old\.txt.*new\.txt/)
  assert.equal(calls.length, 0)

  cancelConfirm()
  assert.equal(calls.length, 0)
  assert.deepEqual(renamed, [])

  menu.openAt({ clientX: 10, clientY: 10, preventDefault() {} }, { path: 'old.txt', name: 'old.txt', isDir: false })
  menu.startMode('rename')
  menu.state.draft = 'new.txt'
  await menu.submit()
  await acceptConfirm()
  assert.equal(calls.length, 1)
  assert.equal(calls[0].url, '/api/workspace/rename')
  assert.deepEqual(renamed, [['old.txt', 'new.txt']])

  // 2. 单选删除 -> 必须弹确认框，确认才删
  calls.length = 0
  menu.openAt({ clientX: 10, clientY: 10, preventDefault() {} }, { path: 'new.txt', name: 'new.txt', isDir: false })
  menu.startMode('delete')
  assert.equal(menu.state.open, false)
  assert.equal(confirmDialog.open, true)
  assert.equal(confirmDialog.title, '确认删除')
  assert.equal(calls.length, 0)

  await acceptConfirm()
  assert.equal(calls.length, 1)
  assert.equal(calls[0].url, '/api/workspace/delete')
  assert.deepEqual(deleted, ['new.txt'])
})

test('批次 C 源码契约：Tree 行多选样式、无边框厚度、拖拽移动与 renameNode 复用', async () => {
  const tree = await read('components/FileTree.vue')
  const row = await read('components/FileTreeRow.vue')
  const menus = await read('composables/useWorkbenchMenus.js')
  const explorerCss = await read('styles/vscode-explorer.css')

  assert.match(row, /'is-selected': props\.selected/)
  assert.match(row, /'is-drop-target': props\.dropTarget/)
  assert.match(row, /draggable="true"/)
  assert.equal(/tabindex\s*=/.test(stripComments(row)), false, 'FileTreeRow 不得加 tabindex')

  assert.match(tree, /toggleSelect/)
  assert.match(tree, /selectRange/)
  assert.match(tree, /emit\('move'/)
  assert.match(menus, /renameNode\(from, nextPath\)/)
  assert.match(menus, /retargetTabs\(from, nextPath\)/)

  const selectedRule = /\.wb-tree-row\.is-selected\s*\{([^}]*)\}/.exec(explorerCss)
  assert.ok(selectedRule, 'vscode-explorer.css 必须定义 .wb-tree-row.is-selected')
  assert.equal(/border/.test(selectedRule[1]), false, 'is-selected 不得加边框厚度')
  assert.match(explorerCss, /\.wb-tree-row\.is-drop-target/)
})
