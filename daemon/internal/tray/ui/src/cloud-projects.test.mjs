// 云端项目列表、首次下载并切换工作区及存储位置设置契约（批次三）。

import assert from 'node:assert/strict'
import test from 'node:test'
import { readFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { flushMicrotasks, installGlobals, makeJSONResponse } from './test_helpers.mjs'
import { setSessionState, uiSession } from './composables/useSession.js'

const srcRoot = path.dirname(fileURLToPath(import.meta.url))
const read = (rel) => readFile(path.join(srcRoot, rel), 'utf8')
const bridge = await import('./composables/workbenchBridge.js')

let seq = 0
async function loadFreshModules() {
  const tag = ++seq
  const account = await import(`./composables/useAccount.js`)
  const projects = await import(`./composables/useCloudProjects.js`)
  const settings = await import(`./composables/useSettings.js?s=${tag}`)
  return { account, projects, settings }
}

test('未登录时不请求云端项目也不伪造数据，登录后可拉取列表、首次下载并直接切已下载项', async () => {
  const { account, projects } = await loadFreshModules()
  setSessionState('ready', ['settings', 'workspace-read', 'workspace-write'])

  // 1. 先确保处于未登录态
  installGlobals({
    fetchImpl: async (url) => {
      if (url === '/api/account/state') return makeJSONResponse(200, { loggedIn: false })
      return makeJSONResponse(404, {})
    },
  })
  await account.loadAccountState()
  assert.equal(account.uiAccount.loggedIn, false)

  const { fetchCalls: unauthCalls } = installGlobals({
    fetchImpl: async () => makeJSONResponse(200, { loggedIn: true, projects: [] }),
  })
  assert.equal(await projects.loadCloudProjects(), false)
  assert.equal(unauthCalls.length, 0, '未登录不得请求 /api/account/projects')
  assert.deepEqual(projects.uiCloudProjects.projects, [])

  // 2. 登录并通过 /api/account/projects 拉取项目，点击未下载项目完成传输并切工作区
  const selected = []
  bridge.workbenchHost.value = { selectWorkspace: (id) => selected.push(id) }

  let resolveTransfer
  const transferGate = new Promise((r) => { resolveTransfer = r })
  let transferCalls = 0

  const { fetchCalls } = installGlobals({
    fetchImpl: async (url, init = {}) => {
      if (url === '/api/account/login') {
        return makeJSONResponse(200, { loggedIn: true, userId: 7, username: 'stu', serverUrl: 'https://labex.example.com' })
      }
      if (url === '/api/account/projects') {
        return makeJSONResponse(200, {
          loggedIn: true,
          storageDir: 'D:\\LabexAgent\\projects',
          projects: [
            { projectId: 42, projectName: 'Demo', fileCount: 3, totalSize: 2048, downloaded: false },
            { projectId: 43, projectName: 'Ready', fileCount: 5, totalSize: 4096, downloaded: true, localFolderId: -2, localPath: 'D:\\LabexAgent\\projects\\43-Ready' },
          ],
        })
      }
      if (url === '/api/account/projects/transfer') {
        transferCalls += 1
        await transferGate
        return makeJSONResponse(200, { projectId: 42, projectName: 'Demo', localFolderId: -1, dir: 'D:\\LabexAgent\\projects\\42-Demo' })
      }
      if (url === '/api/workspaces') {
        return makeJSONResponse(200, {
          cloud: [],
          local: [
            { id: -1, name: 'Demo', path: 'D:\\LabexAgent\\projects\\42-Demo', exists: true, lastOpenedAt: 10 },
            { id: -2, name: 'Ready', path: 'D:\\LabexAgent\\projects\\43-Ready', exists: true, lastOpenedAt: 9 },
          ],
        })
      }
      if (url === '/api/workspaces/local/touch') {
        const body = JSON.parse(init.body)
        return makeJSONResponse(200, { id: body.id, name: 'Demo', path: 'D:\\LabexAgent\\projects\\42-Demo', exists: true, lastOpenedAt: 99 })
      }
      if (url === '/api/account/logout') {
        return makeJSONResponse(200, { loggedIn: false })
      }
      return makeJSONResponse(404, {})
    },
  })

  assert.equal(await account.loginAccount({ serverUrl: 'https://labex.example.com', username: 'stu', password: 'pw' }), true)
  await flushMicrotasks()
  assert.equal(projects.uiCloudProjects.projects.length, 2)

  // 并发触发同一未下载项目：只发出一次传输请求，且过程中 transferring 标记为 true
  const firstPending = projects.openOrDownloadCloudProject(projects.uiCloudProjects.projects[0])
  assert.equal(projects.isProjectTransferring(42), true)
  assert.equal(await projects.openOrDownloadCloudProject(projects.uiCloudProjects.projects[0]), false)
  assert.equal(transferCalls, 1)

  resolveTransfer()
  assert.equal(await firstPending, true)
  assert.equal(projects.isProjectTransferring(42), false)
  assert.deepEqual(selected, [-1])
  assert.equal(projects.uiCloudProjects.projects[0].downloaded, true)
  assert.equal(projects.uiCloudProjects.projects[0].localFolderId, -1)

  // 点击已下载项目 43：直接切工作区，不再调用 /transfer
  const beforeLen = fetchCalls.filter((c) => c.url === '/api/account/projects/transfer').length
  assert.equal(await projects.openOrDownloadCloudProject(projects.uiCloudProjects.projects[1]), true)
  const afterLen = fetchCalls.filter((c) => c.url === '/api/account/projects/transfer').length
  assert.equal(afterLen, beforeLen)
  assert.deepEqual(selected, [-1, -2])

  // 登出后立即清空云端项目列表
  await account.logoutAccount()
  assert.deepEqual(projects.uiCloudProjects.projects, [])
  bridge.workbenchHost.value = null
})

test('updateProjectStorageDir 仅修改存储位置且不撤销本地会话', async () => {
  const { settings } = await loadFreshModules()
  setSessionState('ready', ['settings'])
  let bodySeen = null
  installGlobals({
    fetchImpl: async (url, init = {}) => {
      if (url === '/api/settings' && init.method === 'POST') {
        bodySeen = JSON.parse(init.body)
        return makeJSONResponse(200, {
          autoStart: false,
          stateDir: 'C:\\LabexAgent',
          projectStorageDir: bodySeen.projectStorageDir,
          projectStorageIsDefault: false,
          restartRequired: false,
          message: '云端项目存储位置已更新，仅影响之后的下载，不会迁移已下载项目',
        })
      }
      return makeJSONResponse(200, {
        stateDir: 'C:\\LabexAgent',
        projectStorageDir: 'D:\\CustomProjects',
        projectStorageIsDefault: false,
        usage: { totalBytes: 0, totalFiles: 0, journal: { bytes: 0, files: 0 }, stats: { bytes: 0, files: 0 }, uiProfile: { bytes: 0, files: 0 }, locks: { bytes: 0, files: 0 } },
      })
    },
  })

  await settings.updateProjectStorageDir('D:\\CustomProjects')
  await flushMicrotasks()
  assert.deepEqual(bodySeen, { projectStorageDir: 'D:\\CustomProjects' })
  assert.equal(uiSession.mode, 'ready')
  assert.match(settings.uiSettings.projectStorageFeedback.message, /仅影响之后/)
})

test('源码断言：WorkspacePicker 渲染云端项目状态与引导，SettingsView 提供云端项目存储设置', async () => {
  const picker = await read('components/WorkspacePicker.vue')
  const settings = await read('views/SettingsView.vue')

  assert.match(picker, /云端项目/)
  assert.match(picker, /formatBytes\(proj\.totalSize\)/)
  assert.match(picker, /正在下载…/)
  assert.match(picker, /已下载/)
  assert.match(picker, /未下载/)
  assert.match(picker, /登录后可查看并下载云端项目/)

  assert.match(settings, /云端项目存储位置/)
  assert.match(settings, /projectStorageDir/)
  assert.match(settings, /projectStorageIsDefault \? '默认位置' : '自定义位置'/)
  assert.match(settings, /不会迁移已下载到本地的项目目录/)
})
