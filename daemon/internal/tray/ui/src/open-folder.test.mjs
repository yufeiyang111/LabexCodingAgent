// 「打开文件夹」契约：两分区列表、云端在前、缺失路径禁用、浏览按钮走
// /api/workspaces/pick、选中本地先 touch 再切工作区、localStorage 恢复。
//
// useOpenFolder 是纯状态层，直接在 node 里驱动；对话框与工作台页只读源码断言。

import assert from 'node:assert/strict'
import test from 'node:test'
import { readFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { flushMicrotasks, installGlobals, makeJSONResponse } from './test_helpers.mjs'
import { setSessionState, uiSession } from './composables/useSession.js'

const srcRoot = path.dirname(fileURLToPath(import.meta.url))
const read = (rel) => readFile(path.join(srcRoot, rel), 'utf8')

let seq = 0
const freshModule = () => import(`./composables/useOpenFolder.js?fresh=${++seq}`)

const bridge = await import('./composables/workbenchBridge.js')

const cloudEntry = { projectId: 42, name: '', path: 'D:\\cloud', exists: true }
const localEntry = { id: -1, name: 'local', path: 'D:\\local', exists: true, lastOpenedAt: 5 }
const missingEntry = { id: -2, name: 'gone', path: 'Z:\\nope', exists: false, lastOpenedAt: 9 }

const json = (status, body) => makeJSONResponse(status, body)

test('loadWorkspaces 拉云端与本地两分区，最近打开取前 5 条', async () => {
  setSessionState('ready', ['workspace-read'])
  const { fetchCalls } = installGlobals({
    fetchImpl: async (url) => {
      assert.equal(url, '/api/workspaces')
      return json(200, {
        cloud: [cloudEntry],
        local: [localEntry, missingEntry, { ...localEntry, id: -3 }, { ...localEntry, id: -4 }, { ...localEntry, id: -5 }, { ...localEntry, id: -6 }],
      })
    },
  })
  const m = await freshModule()
  assert.equal(m.uiOpenFolder.loaded, false, '初始 loaded 为 false')

  assert.equal(await m.loadWorkspaces(), true)
  assert.equal(m.uiOpenFolder.loaded, true)
  assert.equal(m.uiOpenFolder.cloud.length, 1)
  assert.equal(m.uiOpenFolder.local.length, 6)
  assert.equal(m.recentFolders.value.length, 5, '「最近打开」子菜单只列 5 条')
  assert.equal(fetchCalls.length, 1)
  assert.equal(m.uiOpenFolder.error, '')
})

test('选中本地文件夹先 touch，再交给工作台切换；云端项目不 touch', async () => {
  setSessionState('ready', ['workspace-read', 'workspace-write'])
  const selected = []
  bridge.workbenchHost.value = { selectWorkspace: (id) => selected.push(id) }
  const { fetchCalls } = installGlobals({
    fetchImpl: async () => json(200, { ...localEntry, lastOpenedAt: 99 }),
  })
  const m = await freshModule()

  assert.equal(await m.selectWorkspace(-1, 'local'), true)
  assert.deepEqual(
    fetchCalls.map((call) => call.url),
    ['/api/workspaces/local/touch'],
  )
  assert.equal(JSON.parse(fetchCalls[0].init.body).id, -1)
  assert.deepEqual(selected, [-1])

  assert.equal(await m.selectWorkspace(42, 'cloud'), true)
  assert.equal(fetchCalls.length, 1, '云端项目不得 touch')
  assert.deepEqual(selected, [-1, 42])
  bridge.workbenchHost.value = null
})

test('点「浏览…」走 /api/workspaces/pick；取消什么都不做，选中则登记并切过去', async () => {
  setSessionState('ready', ['workspace-read', 'workspace-write'])
  const selected = []
  bridge.workbenchHost.value = { selectWorkspace: (id) => selected.push(id) }
  let picked = { cancelled: true }
  const { fetchCalls } = installGlobals({
    fetchImpl: async (url) => {
      if (url === '/api/workspaces/pick') return json(200, picked)
      if (url === '/api/workspaces/local/add') return json(200, localEntry)
      if (url === '/api/workspaces') return json(200, { cloud: [], local: [localEntry] })
      if (url === '/api/workspaces/local/touch') return json(200, localEntry)
      return json(404, { code: 'not_found', message: '未预期的接口' })
    },
  })
  const m = await freshModule()

  assert.equal(await m.pickFolder(), false, '用户取消不是错误')
  assert.deepEqual(
    fetchCalls.map((call) => call.url),
    ['/api/workspaces/pick'],
  )
  assert.deepEqual(selected, [])

  picked = { path: 'D:\\local' }
  assert.equal(await m.pickFolder(), true)
  assert.deepEqual(
    fetchCalls.map((call) => call.url),
    [
      '/api/workspaces/pick',
      '/api/workspaces/pick',
      '/api/workspaces/local/add',
      '/api/workspaces',
      '/api/workspaces/local/touch',
    ],
  )
  assert.deepEqual(selected, [-1])
  bridge.workbenchHost.value = null
})

test('登记失败如实报错，不切换工作区', async () => {
  setSessionState('ready', ['workspace-read', 'workspace-write'])
  const selected = []
  bridge.workbenchHost.value = { selectWorkspace: (id) => selected.push(id) }
  installGlobals({
    fetchImpl: async () => json(400, { code: 'invalid_path', message: '路径必须是绝对路径' }),
  })
  const m = await freshModule()

  assert.equal(await m.addLocalFolder('relative'), false)
  assert.match(m.uiOpenFolder.error, /绝对路径/)
  assert.deepEqual(selected, [])
  bridge.workbenchHost.value = null
})

test('移除只从列表移除，并重新拉一次列表', async () => {
  setSessionState('ready', ['workspace-read', 'workspace-write'])
  const { fetchCalls } = installGlobals({
    fetchImpl: async (url) => {
      if (url === '/api/workspaces/local/remove') return json(200, { id: -1 })
      return json(200, { cloud: [], local: [] })
    },
  })
  const m = await freshModule()

  assert.equal(await m.removeLocalFolder(-1), true)
  assert.deepEqual(
    fetchCalls.map((call) => call.url),
    ['/api/workspaces/local/remove', '/api/workspaces'],
  )
})

test('缺少权限不发请求；会话被撤销后不再信任本地能力', async () => {
  setSessionState('ready', ['sync'])
  const { fetchCalls } = installGlobals({ fetchImpl: async () => json(200, {}) })
  const m = await freshModule()
  assert.equal(await m.loadWorkspaces(), false)
  assert.equal(m.uiOpenFolder.loaded, true, '缺权限失败后也应置为 loaded=true，不能永远等待')
  assert.equal(fetchCalls.length, 0)
  assert.match(m.uiOpenFolder.error, /workspace-read/)

  setSessionState('ready', ['workspace-read'])
  installGlobals({
    fetchImpl: async () => json(401, { code: 'session_revoked', message: 'revoked' }),
  })
  assert.equal(await m.loadWorkspaces(), false)
  assert.equal(uiSession.mode, 'revoked')
  assert.equal(m.uiOpenFolder.loaded, true)
})

test('会话仍在 exchanging 时 loadWorkspaces 不提前置 loaded=true，避免冷启动误判为空工作区', async () => {
  setSessionState('exchanging', [])
  installGlobals({ fetchImpl: async () => json(200, { cloud: [], local: [] }) })
  const m = await freshModule()
  assert.equal(await m.loadWorkspaces(), false)
  assert.equal(m.uiOpenFolder.loaded, false)

  setSessionState('ready', ['workspace-read'])
  installGlobals({ fetchImpl: async () => json(500, { message: 'boom' }) })
  assert.equal(await m.loadWorkspaces(), false)
  assert.equal(m.uiOpenFolder.loaded, true, '接口返回 500 失败后也置 loaded=true')
})

test('只有 Windows 提供系统目录选择器', async () => {
  setSessionState('ready', ['workspace-read', 'workspace-write'])
  installGlobals({
    fetchImpl: async (url) => {
      if (url === '/api/status') return json(200, { os: 'windows' })
      return json(200, { cloud: [], local: [] })
    },
  })
  const desktop = await import('./composables/useDesktopState.js')
  await desktop.refreshStatus({ manual: true })
  const m = await freshModule()
  assert.equal(m.pickerSupported.value, true)
})

test('对话框两个分区都在，云端在前，缺失路径禁用，「浏览…」调 pickFolder', async () => {
  const dialog = await read('components/OpenFolderDialog.vue')
  const row = await read('components/WorkspaceListRow.vue')
  const cloudAt = dialog.indexOf('云端项目')
  const localAt = dialog.indexOf('最近打开的本地文件夹')
  assert.ok(cloudAt > 0 && localAt > cloudAt, '云端分区必须排在本地分区前面')
  assert.match(row, /:disabled="!entry\.exists"/)
  assert.match(row, /⚠ 目录不存在/)
  assert.match(dialog, /@click="pickFolder"/)
  assert.match(dialog, /v-if="pickerSupported"/, '非 Windows 隐藏「浏览…」')
  assert.match(dialog, /manualPath/, '保留手动输入路径的入口')
})

test('对话框布局与选中状态：防横向溢出、独立滚动区、筛选框与「打开」按钮联动', async () => {
  const dialog = await read('components/OpenFolderDialog.vue')
  const css = await read('styles/vscode-dialog.css')
  assert.match(css, /overflow-x:\s*hidden/)
  assert.match(css, /\.vsc-dialog-body\s*\{[\s\S]*overflow-y:\s*auto/)
  assert.match(dialog, /class="vsc-dialog-body"/)
  assert.match(dialog, /class="vsc-dlg-search-input"/)
  assert.match(dialog, /:disabled="!canOpen"/)
  assert.match(dialog, /@click="openSelected"/)

  setSessionState('ready', ['workspace-read', 'workspace-write'])
  const selected = []
  bridge.workbenchHost.value = { selectWorkspace: (id) => selected.push(id) }
  const { sandbox } = installGlobals({
    fetchImpl: async (url) => {
      if (url === '/api/workspaces') {
        return json(200, {
          cloud: [cloudEntry],
          local: [localEntry, missingEntry],
        })
      }
      if (url === '/api/workspaces/local/touch') return json(200, localEntry)
      return json(404, {})
    },
  })
  sandbox.localStorage.setItem('labex-workbench-workspace', '-1')
  const m = await freshModule()

  await m.openFolderDialog()
  assert.equal(m.uiOpenFolder.selectedKey, 'local:-1', '打开对话框时默认选中当前工作区')
  assert.equal(m.select('local:-2'), false, '目录不存在的项不可选中')
  assert.equal(m.uiOpenFolder.selectedKey, 'local:-1')
  assert.equal(m.select('cloud:42'), true)
  assert.equal(m.uiOpenFolder.selectedKey, 'cloud:42')
  assert.equal(await m.openSelected(), true)
  assert.deepEqual(selected, [42])
  assert.equal(m.uiOpenFolder.open, false)
  bridge.workbenchHost.value = null
})

test('工作台记住上次打开的工作区，失效才退回第一个云端绑定', async () => {
  const view = await read('views/WorkbenchView.vue')
  const openFolder = await read('composables/useOpenFolder.js')
  const selection = await read('composables/useWorkspaceSelection.js')
  assert.match(openFolder, /labex-workbench-workspace/)
  assert.match(openFolder, /export function readStoredWorkspaceId/)
  assert.match(openFolder, /export function storeWorkspaceId/)
  assert.match(selection, /readStoredWorkspaceId/)
  assert.match(selection, /storeWorkspaceId/)
  assert.match(selection, /restoreWorkspace/)
  // 负数 id 是本地文件夹：状态刷新不得把工作区自动选回第一个云端绑定。
  assert.match(selection, /projectId\.value < 0/)
  assert.match(view, /useWorkspaceSelection/)
  // 侧栏头部的「打开」按钮与菜单「文件 → 打开文件夹…」走同一个对话框。
  assert.match(view, /@open="openFolderDialog"/)
})
