// 批次 A 契约：侧栏面板切换持久化、工作区搜索请求/分组/截断/错误与跳转复用 openFile(pendingPosition)。

import assert from 'node:assert/strict'
import test from 'node:test'
import { readFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { installGlobals, makeJSONResponse } from './test_helpers.mjs'
import { setSessionState, uiSession } from './composables/useSession.js'
import {
  initSidebarPanel,
  PANEL_EXPLORER,
  PANEL_SEARCH,
  readSidebarPanel,
  setSidebarPanel,
  SIDEBAR_PANEL_KEY,
  sidebarPanel,
} from './composables/useSidebarPanel.js'
import { groupSearchMatches, useWorkspaceSearch } from './composables/useWorkspaceSearch.js'

const srcRoot = path.dirname(fileURLToPath(import.meta.url))
const read = (rel) => readFile(path.join(srcRoot, rel), 'utf8')

const fakeStorage = (initial = {}) => {
  const data = new Map(Object.entries(initial))
  return {
    data,
    getItem: (key) => (data.has(key) ? data.get(key) : null),
    setItem: (key, value) => data.set(key, String(value)),
  }
}

test('useSidebarPanel 读取、切换与持久化到 localStorage', () => {
  const storage = fakeStorage()
  assert.equal(readSidebarPanel(storage), PANEL_EXPLORER)

  setSidebarPanel(storage, PANEL_SEARCH)
  assert.equal(sidebarPanel.value, PANEL_SEARCH)
  assert.equal(storage.data.get(SIDEBAR_PANEL_KEY), PANEL_SEARCH)

  initSidebarPanel(fakeStorage({ [SIDEBAR_PANEL_KEY]: 'invalid' }))
  assert.equal(sidebarPanel.value, PANEL_EXPLORER)

  initSidebarPanel(fakeStorage({ [SIDEBAR_PANEL_KEY]: PANEL_SEARCH }))
  assert.equal(sidebarPanel.value, PANEL_SEARCH)
})

test('groupSearchMatches 按文件分组保留出现顺序并拆分文件名与目录', () => {
  const grouped = groupSearchMatches([
    { path: 'src/main.go', line: 10, text: 'func main() {}' },
    { path: 'README.md', line: 1, text: '# Demo' },
    { path: 'src/main.go', line: 22, text: 'println("ok")' },
  ])
  assert.equal(grouped.length, 2)
  assert.equal(grouped[0].path, 'src/main.go')
  assert.equal(grouped[0].fileName, 'main.go')
  assert.equal(grouped[0].dirPath, 'src')
  assert.equal(grouped[0].items.length, 2)
  assert.equal(grouped[1].dirPath, '')
  assert.equal(grouped[1].fileName, 'README.md')
})

test('useWorkspaceSearch 发出带过滤参数的 GET 请求，覆盖命中、截断、无命中与出错态', async () => {
  setSessionState('ready', ['workspace-read'])
  const calls = []
  let nextResp = () =>
    makeJSONResponse(200, {
      matches: [
        { path: 'a.go', line: 3, text: 'hit 1' },
        { path: 'sub/b.go', line: 9, text: 'hit 2' },
      ],
      nextOffset: 2,
      truncated: true,
      scannedFiles: 120,
    })

  installGlobals({
    fetchImpl: async (url) => {
      calls.push(url)
      return nextResp()
    },
  })

  let projectId = 42
  const search = useWorkspaceSearch({ getProjectId: () => projectId })
  search.state.query = 'FindMe'
  search.state.include = '*.go'
  search.state.caseSensitive = true
  await search.runSearch()

  assert.equal(calls.length, 1)
  const query = new URL(calls[0], 'http://127.0.0.1/').searchParams
  assert.equal(query.get('projectId'), '42')
  assert.equal(query.get('q'), 'FindMe')
  assert.equal(query.get('mode'), 'content')
  assert.equal(query.get('caseSensitive'), 'true')
  assert.equal(query.get('include'), '*.go')
  assert.equal(search.state.truncated, true)
  assert.equal(search.state.scannedFiles, 120)
  assert.equal(search.grouped.value.length, 2)

  // 无命中
  nextResp = () => makeJSONResponse(200, { matches: [], nextOffset: 0, truncated: false, scannedFiles: 5 })
  await search.runSearch()
  assert.equal(search.state.searched, true)
  assert.equal(search.grouped.value.length, 0)
  assert.equal(search.state.truncated, false)

  // 出错态
  nextResp = () => makeJSONResponse(400, { code: 'invalid_request', message: 'include 语法错' })
  await search.runSearch()
  assert.match(search.state.error, /include 语法错/)

  // 未选项目不发请求
  const countBefore = calls.length
  projectId = null
  await search.runSearch()
  assert.equal(calls.length, countBefore)
  assert.match(search.state.error, /打开文件夹/)
})

test('缺少 workspace-read 权限时不发请求，401/session_revoked 同步更新会话态', async () => {
  setSessionState('ready', ['settings'])
  const calls = []
  installGlobals({
    fetchImpl: async (url) => {
      calls.push(url)
      return makeJSONResponse(401, { code: 'session_revoked', message: 'revoked' })
    },
  })

  const search = useWorkspaceSearch({ getProjectId: () => 42 })
  search.state.query = 'hello'
  await search.runSearch()
  assert.equal(calls.length, 0)
  assert.match(search.state.error, /workspace-read/)

  setSessionState('ready', ['workspace-read'])
  await search.runSearch()
  assert.equal(uiSession.mode, 'revoked')
})

test('搜索面板、Ctrl+Shift+F 快捷键、openFile({ pendingPosition }) 与模板不直接碰 window 全部到位', async () => {
  const view = await read('views/WorkbenchView.vue')
  const panel = await read('components/SearchPanel.vue')
  const tabs = await read('components/WorkbenchSidebarTabs.vue')
  const app = await read('App.vue')
  const items = await read('composables/useMenuItems.js')
  const actions = await read('composables/useMenuActions.js')
  const monaco = await read('components/MonacoHost.vue')

  assert.match(view, /WorkbenchSidebarTabs/)
  assert.match(view, /SearchPanel/)
  assert.match(view, /pendingPosition:\s*\{\s*line:\s*hit\.line \|\| 1,\s*column:\s*1\s*\}/)
  assert.match(view, /initSidebarPanel\(window\.localStorage\)/)

  // Vue 模板禁止直接出现 window.*。
  for (const [name, src] of [
    ['WorkbenchView.vue', view],
    ['SearchPanel.vue', panel],
    ['WorkbenchSidebarTabs.vue', tabs],
  ]) {
    const tpl = src.slice(src.indexOf('<template>'))
    assert.equal(/\bwindow\./.test(tpl), false, `${name} 模板禁止直接访问 window`)
  }

  assert.match(panel, /没有找到匹配结果/)
  assert.match(panel, /结果已截断/)
  assert.match(panel, /输入关键词/)
  assert.match(items, /id:\s*'search'[\s\S]*Ctrl\+Shift\+F/)
  assert.match(actions, /'view\.search':\s*\(\) => callInWorkbench\('openSearch'\)/)
  assert.match(app, /key === 'f'[\s\S]*runMenuAction\('view\.search'\)/)
  assert.match(monaco, /revealSeq/)
})
