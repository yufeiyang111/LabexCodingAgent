// 工作台空态契约：
// 会话不可用 > 零工作区 > 当前工作区目录不存在 > 正常；
// 根目录 404 not_found 归入用户态，不写入侧栏读取错误 rootError；
// workspaceOptions 的 exists 读取自 /api/workspaces 的 cloud / local。

import assert from 'node:assert/strict'
import test from 'node:test'
import { readFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { ref } from 'vue'
import { installGlobals, makeJSONResponse } from './test_helpers.mjs'
import { resolveWorkbenchEmpty, useWorkbenchEmpty } from './composables/useWorkbenchEmpty.js'
import { setSessionState } from './composables/useSession.js'

const srcRoot = path.dirname(fileURLToPath(import.meta.url))
const read = (rel) => readFile(path.join(srcRoot, rel), 'utf8')

let seq = 0
const freshWorkspace = () => import(`./composables/useWorkspace.js?empty=${++seq}`)

test('emptyState 各状态与优先级：会话不可用 > 零工作区 > 目录不存在 > 正常', () => {
  const unavailable = resolveWorkbenchEmpty({
    readReason: '当前通过浏览器只读打开',
    workspaceCount: 0,
    currentWorkspace: { projectId: 42, exists: false, path: 'C:\\missing' },
  })
  assert.equal(unavailable.title, '工作台不可用')
  assert.equal(unavailable.hint, '当前通过浏览器只读打开')
  assert.equal(unavailable.action, '')

  const zero = resolveWorkbenchEmpty({
    readReason: '',
    workspaceCount: 0,
    currentWorkspace: { projectId: 42, exists: false, path: 'C:\\missing' },
  })
  assert.equal(zero.title, '尚未打开任何文件夹')
  assert.equal(zero.action, '打开文件夹…')

  const missing = resolveWorkbenchEmpty({
    readReason: '',
    workspaceCount: 1,
    currentWorkspace: {
      id: 42,
      kind: 'cloud',
      name: '',
      path: 'C:\\Users\\demo\\AppData\\Local\\Temp\\missing-dir',
      exists: false,
    },
  })
  assert.equal(missing.title, '当前工作区的目录不存在')
  assert.match(missing.hint, /C:\\Users\\demo\\AppData\\Local\\Temp\\missing-dir/)
  assert.match(missing.hint, /项目 42/)
  assert.equal(missing.action, '选择其他文件夹…')

  const readReason = ref('')
  const workspaceOptions = ref([{ id: 42, kind: 'cloud', path: 'D:\\ok', exists: true }])
  const currentWorkspace = ref(workspaceOptions.value[0])
  const reactiveState = useWorkbenchEmpty({ readReason, workspaceOptions, currentWorkspace })
  assert.equal(reactiveState.value, null)

  currentWorkspace.value = { id: 42, kind: 'cloud', path: 'D:\\gone', exists: false }
  assert.equal(reactiveState.value.title, '当前工作区的目录不存在')
})

test('useWorkspace 对根目录 404 not_found 不写 node.error，真实读取失败才写 error', async () => {
  setSessionState('ready', ['workspace-read'])
  let mode = 'not_found'
  installGlobals({
    fetchImpl: async () => {
      if (mode === 'not_found') {
        return makeJSONResponse(404, { code: 'not_found', message: '目录不存在' })
      }
      return makeJSONResponse(500, { code: 'io_error', message: '磁盘读写错误' })
    },
  })
  const ws = await freshWorkspace()
  await ws.selectProject(42)
  assert.equal(ws.uiWorkspace.nodes[''].notFound, true)
  assert.equal(ws.uiWorkspace.nodes[''].error, '', '目录不存在不写入 rootError')
  assert.equal(ws.uiWorkspace.error, '')

  mode = 'error'
  await ws.loadDir('')
  assert.equal(ws.uiWorkspace.nodes[''].notFound, false)
  assert.equal(ws.uiWorkspace.nodes[''].error, '磁盘读写错误', '真实读取失败仍显示侧栏错误')
})

test('useWorkspaceSelection 为云端与本地工作区都填充 exists 字段', async () => {
  setSessionState('ready', ['workspace-read'])
  installGlobals({
    fetchImpl: async (url) => {
      if (url === '/api/status') {
        return makeJSONResponse(200, {
          bindings: [{ projectId: 42, localPath: 'C:\\missing' }],
        })
      }
      if (url === '/api/workspaces') {
        return makeJSONResponse(200, {
          cloud: [{ projectId: 42, name: '', path: 'C:\\missing', exists: false }],
          local: [{ id: -1, name: 'workA', path: 'D:\\workA', exists: true, lastOpenedAt: 10 }],
        })
      }
      return makeJSONResponse(404, { code: 'not_found', message: '目录不存在' })
    },
  })
  const desktop = await import('./composables/useDesktopState.js')
  const openFolder = await import('./composables/useOpenFolder.js')
  await desktop.refreshStatus({ manual: true })
  await openFolder.loadWorkspaces()
  const { useWorkspaceSelection } = await import('./composables/useWorkspaceSelection.js')
  const sel = useWorkspaceSelection()
  await sel.restoreWorkspace()
  const cloudOpt = sel.workspaceOptions.value.find((item) => item.id === 42)
  const localOpt = sel.workspaceOptions.value.find((item) => item.id === -1)
  assert.ok(cloudOpt && localOpt)
  assert.equal(cloudOpt.exists, false, '云端项 exists 应来自 /api/workspaces')
  assert.equal(localOpt.exists, true, '本地项 exists 应来自 /api/workspaces')
  assert.equal(sel.currentWorkspace.value.exists, false)
})

test('源码断言：目录不存在时不渲染 FileTree 与底部红字，空态复用对话框按钮类', async () => {
  const view = await read('views/WorkbenchView.vue')
  const pane = await read('components/WorkbenchEditorPane.vue')
  const empty = await read('components/WorkbenchEmpty.vue')
  assert.match(view, /<FileTree\s+v-if="!emptyState"/)
  assert.match(view, /<div\s+v-if="!emptyState && rootError"/)
  // 空态渲染在编辑器区（WorkbenchEditorPane），按钮动作回传到 WorkbenchView。
  assert.match(pane, /<WorkbenchEmpty\b[\s\S]*@action="emit\('open-folder'\)"/)
  assert.match(view, /<WorkbenchEditorPane[\s\S]*@open-folder="openFolderDialog"/)
  assert.match(empty, /class="vsc-dlg-btn vsc-dlg-btn-primary wb-empty-action"/)
})
