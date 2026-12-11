// Side Bar 工作区下拉与管理对话框扩展契约：
// 展开/收起、Escape、外部点击、筛选、缺失项禁点与跳过导航、本地 touch、
// 移除当前工作区回退、formatRelativeTime 边界、组件源码约束。

import assert from 'node:assert/strict'
import test from 'node:test'
import { readFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { installGlobals, makeJSONResponse } from './test_helpers.mjs'
import { formatRelativeTime, pathTail, workspaceLabel } from './composables/labels.js'
import { filterWorkspaces } from './composables/useWorkspaceFilter.js'
import { useWorkspacePicker } from './composables/useWorkspacePicker.js'
import { setSessionState } from './composables/useSession.js'

const srcRoot = path.dirname(fileURLToPath(import.meta.url))
const read = (rel) => readFile(path.join(srcRoot, rel), 'utf8')
const bridge = await import('./composables/workbenchBridge.js')

let seq = 0
const freshOpenFolder = () => import(`./composables/useOpenFolder.js?picker=${++seq}`)

const cloudA = { projectId: 42, name: '', path: 'D:\\ai\\232013\\workspace', exists: true }
const cloudMissing = { projectId: 43, name: '旧项目', path: 'C:\\legacy\\workspace', exists: false }
const localA = { id: -1, name: 'LabexAgent', path: 'D:\\LabexAgent', exists: true, lastOpenedAt: 100 }
const localB = { id: -2, name: 'scratch', path: 'C:\\Users\\35475\\Desktop\\scratch', exists: true, lastOpenedAt: 80 }
const localMissing = { id: -3, name: 'missing-local', path: 'C:\\Temp\\missing-local', exists: false, lastOpenedAt: 60 }

const makeTarget = (matchedSelectors = []) => ({
  closest(sel) {
    return matchedSelectors.includes(sel) ? {} : null
  },
})

test('下拉展开/收起、Escape 关闭、外部点击关闭', () => {
  let loads = 0
  const picker = useWorkspacePicker({
    getCloud: () => [cloudA],
    getLocal: () => [localA],
    onLoadWorkspaces: () => {
      loads += 1
    },
  })

  assert.equal(picker.state.open, false)
  picker.toggle()
  assert.equal(picker.state.open, true)
  assert.equal(loads, 1, '展开时应拉取最新工作区列表')

  // 点击头部与面板内部不关闭
  assert.equal(picker.onDocumentMouseDown({ target: makeTarget(['.vsc-sidebar-header']) }), false)
  assert.equal(picker.state.open, true)
  assert.equal(picker.onDocumentMouseDown({ target: makeTarget(['.vsc-picker']) }), false)
  assert.equal(picker.state.open, true)

  // 点击外部关闭
  assert.equal(picker.onDocumentMouseDown({ target: makeTarget([]) }), true)
  assert.equal(picker.state.open, false)

  // Escape 关闭
  picker.open()
  picker.setQuery('lab')
  assert.equal(picker.onKeydown({ key: 'Escape' }), true)
  assert.equal(picker.state.open, false)
  assert.equal(picker.state.query, '')
})

test('filterWorkspaces 名称命中、路径命中、大小写不敏感、无命中', () => {
  const cloud = [cloudA, cloudMissing]
  const local = [localA, localB, localMissing]

  assert.deepEqual(filterWorkspaces(cloud, local, ''), { cloud, local })

  const byName = filterWorkspaces(cloud, local, 'SCRATCH')
  assert.equal(byName.cloud.length, 0)
  assert.deepEqual(byName.local.map((x) => x.id), [-2])

  const byCloudLabel = filterWorkspaces(cloud, local, '项目 42')
  assert.deepEqual(byCloudLabel.cloud.map((x) => x.projectId), [42])
  assert.equal(byCloudLabel.local.length, 0)

  const byPath = filterWorkspaces(cloud, local, 'DESKTOP\\scratch')
  assert.deepEqual(byPath.local.map((x) => x.id), [-2])

  const byMiss = filterWorkspaces(cloud, local, 'no-such-workspace-xyz')
  assert.equal(byMiss.cloud.length, 0)
  assert.equal(byMiss.local.length, 0)
})

test('缺失项不可点击且不参与 ↑↓ 键盘导航', () => {
  const picked = []
  const picker = useWorkspacePicker({
    getCloud: () => [cloudA, cloudMissing],
    getLocal: () => [localMissing, localA],
    onSelectWorkspace: (id, kind) => {
      picked.push([id, kind])
      return true
    },
  })

  picker.open()
  assert.equal(picker.pickEntry(cloudMissing, 'cloud'), false)
  assert.equal(picker.pickEntry(localMissing, 'local'), false)
  assert.deepEqual(picked, [])

  assert.deepEqual(
    picker.selectableItems.value.map((item) => item.key),
    ['cloud:42', 'local:-1'],
    '仅存在的项进入键盘导航候选',
  )

  // 向下两次：cloud:42 -> local:-1，跳过全部缺失项
  picker.onKeydown({ key: 'ArrowDown' })
  assert.equal(picker.activeKey.value, 'cloud:42')
  picker.onKeydown({ key: 'ArrowDown' })
  assert.equal(picker.activeKey.value, 'local:-1')
  picker.onKeydown({ key: 'Enter' })
  assert.deepEqual(picked, [[-1, 'local']])
  assert.equal(picker.state.open, false)

  // 向上循环到最后一个可用项
  picker.open()
  picker.onKeydown({ key: 'ArrowUp' })
  assert.equal(picker.activeKey.value, 'local:-1')
})

test('下拉选中本地先 touch 再切，云端不 touch', async () => {
  setSessionState('ready', ['workspace-read', 'workspace-write'])
  const selected = []
  bridge.workbenchHost.value = { selectWorkspace: (id) => selected.push(id) }
  const { fetchCalls } = installGlobals({
    fetchImpl: async () => makeJSONResponse(200, localA),
  })
  const m = await freshOpenFolder()

  const picker = useWorkspacePicker({
    getCloud: () => [cloudA],
    getLocal: () => [localA],
    onSelectWorkspace: (id, kind) => m.selectWorkspace(id, kind),
  })

  picker.open()
  await picker.pickEntry(localA, 'local')
  assert.deepEqual(fetchCalls.map((c) => c.url), ['/api/workspaces/local/touch'])
  assert.deepEqual(selected, [-1])

  picker.open()
  await picker.pickEntry(cloudA, 'cloud')
  assert.equal(fetchCalls.length, 1, '云端不发 touch 请求')
  assert.deepEqual(selected, [-1, 42])
  bridge.workbenchHost.value = null
})

test('移除当前工作区后切到剩余第一个（云端优先，其次本地），无剩余回空态', async () => {
  setSessionState('ready', ['workspace-read', 'workspace-write'])
  const switched = []
  let closed = 0
  bridge.workbenchHost.value = {
    selectWorkspace: (id) => switched.push(id),
    closeWorkspace: () => {
      closed += 1
    },
  }

  let nextList = { cloud: [cloudA], local: [localB] }
  const { sandbox } = installGlobals({
    fetchImpl: async (url) => {
      if (url === '/api/workspaces/local/remove') return makeJSONResponse(200, { id: -1 })
      return makeJSONResponse(200, nextList)
    },
  })
  const m = await freshOpenFolder()

  // 场景 1：移除当前本地 -1，剩余云端 42 与本地 -2 -> 优先切到云端 42
  sandbox.localStorage.setItem('labex-workbench-workspace', '-1')
  assert.equal(await m.removeLocalFolder(-1), true)
  assert.deepEqual(switched, [42])
  assert.equal(sandbox.localStorage.getItem('labex-workbench-workspace'), '42')

  // 场景 2：移除当前本地 -2，无云端，剩余本地 -4 -> 切到本地 -4
  nextList = { cloud: [], local: [{ ...localB, id: -4 }] }
  sandbox.localStorage.setItem('labex-workbench-workspace', '-2')
  assert.equal(await m.removeLocalFolder(-2), true)
  assert.deepEqual(switched, [42, -4])
  assert.equal(sandbox.localStorage.getItem('labex-workbench-workspace'), '-4')

  // 场景 3：移除最后一个本地 -4，无可用剩余 -> 回到空态
  nextList = { cloud: [], local: [] }
  assert.equal(await m.removeLocalFolder(-4), true)
  assert.equal(closed, 1)
  assert.equal(sandbox.localStorage.getItem('labex-workbench-workspace'), '')
  bridge.workbenchHost.value = null
})

test('formatRelativeTime 边界与 pathTail / workspaceLabel', () => {
  const now = 1700000000
  assert.equal(formatRelativeTime(0, now), '')
  assert.equal(formatRelativeTime(now - 25, now), '刚刚')
  assert.equal(formatRelativeTime(now - 120, now), '2 分钟前')
  assert.equal(formatRelativeTime(now - 7200, now), '2 小时前')
  assert.equal(formatRelativeTime(now - 90000, now), '昨天')
  assert.equal(formatRelativeTime(now - 3 * 86400, now), '3 天前')
  assert.match(formatRelativeTime(now - 400 * 86400, now), /^\d{4}\/\d{2}\/\d{2}$/)

  assert.equal(pathTail('D:\\LabexAgent'), 'D:\\LabexAgent')
  assert.equal(pathTail('C:\\Users\\35475\\Desktop\\scratch'), '…\\Desktop\\scratch')
  assert.equal(pathTail('/home/alice/projects/demo'), '…/projects/demo')

  assert.equal(workspaceLabel({ projectId: 42, name: '' }), '项目 42')
  assert.equal(workspaceLabel({ projectId: 42, name: '我的项目' }), '我的项目')
  assert.equal(workspaceLabel({ id: -1, name: '', path: 'D:\\LabexAgent' }), 'LabexAgent')
})

test('源码断言：Header 无 select，下拉行与底部两个按钮都调 openFolderDialog', async () => {
  const header = await read('components/WorkbenchSidebarHeader.vue')
  const picker = await read('components/WorkspacePicker.vue')

  assert.equal(/<select\b/.test(header), false, 'Header 不得再有原生 <select>')
  assert.match(header, /class="vsc-proj-btn"/)
  assert.match(header, /<WorkspacePicker\b/)

  assert.match(picker, /class="vsc-pick-row"/)
  const openCalls = picker.match(/openFolderDialog\(/g) || []
  assert.ok(openCalls.length >= 2, '底部两个按钮都必须调用 openFolderDialog')
  assert.match(picker, /openFolderDialog\(\{\s*focusSearch:\s*true\s*\}\)/)
})
