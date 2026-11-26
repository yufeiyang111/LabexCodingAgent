// S7 降级与离线语义真实 Chromium 验收（FR-D-01~03）：
//
// 覆盖 3 个核心场景 + 2 项扩展核查，并在每个关键时刻保存真实截图：
//   1. 只有浏览器可用（无 daemon）→ 点同步 → 目录选择 → 「当前使用浏览器同步（较慢）」→ 同步完成
//   2. 两者都可用、首次使用 → 起真实 labex-daemon → 点同步 → 页面内确认组件（非阻塞 window.confirm）→
//      确认走 daemon → 「正在同步…」+ 进度条 done/total → DevTools Network & FSA 写盘零调用核查
//   3. daemon 掉线后再次点击 → 杀掉 daemon → 点同步 → 必现「桌面端已离线，需要手动切换」确认弹窗
//      （先点取消证明不静默切换，再点改用浏览器写盘完成同步）
//   4. 真实 Chromium file_system_write_guard=2 拒绝 showDirectoryPicker 权限时，UI 显式提示而非静默失败
//
// 用法（后端与 Vite dev server 已就绪）：
//   node scripts/acceptance/sync-s7-browser-acceptance.mjs --api http://127.0.0.1:18080/api --ui http://127.0.0.1:13000

import { execFile, spawn } from 'node:child_process'
import { access, mkdir, mkdtemp, readdir, readFile, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { promisify } from 'node:util'

import { CdpClient } from './cdp-client.mjs'

const execFileAsync = promisify(execFile)
const scriptDir = dirname(fileURLToPath(import.meta.url))
const repoRoot = resolve(scriptDir, '..', '..', '..')

function parseCliArgs(argv) {
  const map = new Map()
  for (let i = 2; i < argv.length; i += 2) {
    const key = argv[i]?.replace(/^--/, '')
    if (key) map.set(key, argv[i + 1] ?? '')
  }
  return map
}

const args = parseCliArgs(process.argv)
const apiBase = args.get('api') || process.env.ACCEPTANCE_API_BASE || 'http://127.0.0.1:18080/api'
const uiBase = args.get('ui') || process.env.ACCEPTANCE_UI_BASE || 'http://127.0.0.1:13000'
const debugPort = Number.parseInt(args.get('cdp-port') || process.env.ACCEPTANCE_CDP_PORT || '19226', 10)
const timeoutMs = Number.parseInt(args.get('timeout-ms') || process.env.ACCEPTANCE_BROWSER_TIMEOUT_MS || '90000', 10)
const screenshotDir = resolve(
  args.get('screenshot-dir')
  || process.env.ACCEPTANCE_SCREENSHOT_DIR
  || join(repoRoot, 'docs', 'iterations', '2026-11-16-desktop-client', 's7', 'screenshots')
)
const daemonExeArg = args.get('daemon-exe') || process.env.ACCEPTANCE_DAEMON_EXE || ''

const CHROME_CANDIDATES = [
  process.env.ACCEPTANCE_CHROME_PATH,
  'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe',
  'C:\\Program Files (x86)\\Google\\Chrome\\Application\\chrome.exe',
  'C:\\Program Files (x86)\\Microsoft\\Edge\\Application\\msedge.exe',
  'C:\\Program Files\\Microsoft\\Edge\\Application\\msedge.exe'
].filter(Boolean)

const runId = crypto.randomUUID().replaceAll('-', '')
const results = []
let token = ''
let userInfo = null
let modelConfigId = null
let workRoot = null
let daemonExePath = ''
let daemonProcess = null
let pairedDeviceId = ''
let browserProcess = null
let cdp = null

function record(name, ok, detail = '') {
  results.push({ name, ok, detail })
  console.log(`${ok ? '✓' : '✗'} ${name}${detail ? ` — ${detail}` : ''}`)
}

function assert(condition, name, detail = '') {
  record(name, Boolean(condition), detail)
  if (!condition) {
    throw new Error(`断言失败：${name}${detail ? `（${detail}）` : ''}`)
  }
}

function delay(ms) {
  return new Promise(resolve => setTimeout(resolve, ms))
}

async function waitFor(check, label, timeout = timeoutMs) {
  const deadline = Date.now() + timeout
  let lastError = null
  while (Date.now() < deadline) {
    try {
      const value = await check()
      if (value) return value
    } catch (error) {
      lastError = error
    }
    await delay(120)
  }
  throw new Error(`等待超时：${label}${lastError ? `（${lastError.message}）` : ''}`)
}

async function api(path, { method = 'GET', body, anonymous = false } = {}) {
  const headers = { Accept: 'application/json' }
  if (!anonymous && token) headers.Authorization = `Bearer ${token}`
  if (body !== undefined) headers['Content-Type'] = 'application/json'
  const response = await fetch(`${apiBase}${path}`, {
    method,
    headers,
    body: body === undefined ? undefined : JSON.stringify(body)
  })
  const payload = await response.json().catch(() => null)
  if (!response.ok || !payload || payload.code !== 0) {
    throw new Error(`API ${method} ${path} failed: ${payload?.message ?? response.status}`)
  }
  return payload.data
}

/** 通过 acceptance_scripted 模型运行一次真实 Agent 回合以产出持久化的 AgentChangeSet。 */
async function triggerScriptedChangeSet(projectId, prompt) {
  const response = await fetch(`${apiBase}/student/projects/${projectId}/agent/stream`, {
    method: 'POST',
    headers: {
      Accept: 'text/event-stream',
      'Content-Type': 'application/json',
      Authorization: `Bearer ${token}`
    },
    body: JSON.stringify({
      message: prompt,
      modelConfigId,
      mode: 'build'
    })
  })
  const sseText = await response.text()
  if (!response.ok || !sseText) {
    throw new Error(`Agent stream failed for project ${projectId}: ${response.status}`)
  }
  const feed = await waitFor(async () => {
    const data = await api(`/student/projects/${projectId}/agent/changes/feed?afterChangeSetId=0&limit=50`)
    const fileCount = (data?.changeSets || []).reduce((sum, cs) => sum + (cs.files?.length || 0), 0)
    return fileCount > 0 ? data : null
  }, `project ${projectId} change feed`)
  return feed
}

async function findBrowserExecutable() {
  for (const candidate of CHROME_CANDIDATES) {
    try {
      await access(candidate)
      return candidate
    } catch {}
  }
  throw new Error('未找到 Chrome/Edge，可用 ACCEPTANCE_CHROME_PATH 指定')
}

async function launchChrome({ port, profileDir, writeGuardBlocked = false }) {
  const executable = await findBrowserExecutable()
  if (writeGuardBlocked) {
    await mkdir(join(profileDir, 'Default'), { recursive: true })
    await writeFile(join(profileDir, 'Default', 'Preferences'), JSON.stringify({
      profile: {
        default_content_setting_values: {
          file_system_write_guard: 2,
          file_system_read_guard: 2
        }
      }
    }))
  }
  const proc = spawn(executable, [
    '--headless=new',
    '--disable-gpu',
    '--no-first-run',
    '--no-default-browser-check',
    '--disable-background-networking',
    `--remote-debugging-port=${port}`,
    `--user-data-dir=${profileDir}`,
    'about:blank'
  ], { stdio: 'ignore', windowsHide: true })

  let page = null
  await waitFor(async () => {
    const targets = await (await fetch(`http://127.0.0.1:${port}/json/list`)).json()
    page = targets.find(t => t.type === 'page' && t.webSocketDebuggerUrl)
    return Boolean(page)
  }, 'CDP 页面目标')

  const ver = await (await fetch(`http://127.0.0.1:${port}/json/version`)).json()
  const client = await CdpClient.connect(page.webSocketDebuggerUrl, { timeoutMs: 15000 })
  await Promise.all([
    client.send('Page.enable'),
    client.send('Runtime.enable'),
    client.send('Network.enable'),
    client.send('Emulation.setDeviceMetricsOverride', {
      width: 1440, height: 920, deviceScaleFactor: 1, mobile: false
    })
  ])
  return { proc, client, browserVersion: ver.Browser }
}

async function capture(client, name) {
  await mkdir(screenshotDir, { recursive: true })
  const outPath = join(screenshotDir, name)
  const { data } = await client.send('Page.captureScreenshot', { format: 'png' })
  await writeFile(outPath, Buffer.from(data, 'base64'))
  return outPath
}

async function openReviewPanel(client, projectId) {
  await client.send('Page.navigate', { url: `${uiBase}/login` })
  await waitFor(() => client.evaluate(`document.readyState === 'complete'`), 'login page')
  await client.evaluate(`(() => {
    localStorage.setItem('token', ${JSON.stringify(token)});
    localStorage.setItem('userInfo', ${JSON.stringify(JSON.stringify(userInfo))});
    return true;
  })()`)
  await client.send('Page.navigate', { url: `${uiBase}/workspace/${projectId}` })
  await waitFor(() => client.evaluate(`Boolean(document.querySelector('.ai-tab'))`), '工作区标签栏')
  await client.evaluate(`(() => {
    const tab = [...document.querySelectorAll('.ai-tab')].find(el => el.textContent.trim() === '审查');
    if (!tab) throw new Error('找不到「审查」标签');
    tab.click();
    return true;
  })()`)
  await waitFor(() => client.evaluate(`Boolean(document.querySelector('.sync-panel'))`), '同步面板')
  // 等 device-availability 探针稳定
  await delay(400)
}

async function installOpfsPicker(client, dirName) {
  return client.evaluate(`(async () => {
    const root = await navigator.storage.getDirectory();
    const dir = await root.getDirectoryHandle(${JSON.stringify(dirName)}, { create: true });
    const names = [];
    for await (const entry of dir.values()) names.push(entry.name);
    for (const name of names) await dir.removeEntry(name, { recursive: true });
    window.__opfsDir = dir;
    window.__pickerCalls = (window.__pickerCalls || 0);
    window.showDirectoryPicker = async () => {
      window.__pickerCalls += 1;
      return dir;
    };
    return dir.name;
  })()`)
}

async function readOpfsFiles(client) {
  return client.evaluate(`(async () => {
    const out = {};
    const walk = async (handle, prefix) => {
      for await (const entry of handle.values()) {
        const path = prefix ? prefix + '/' + entry.name : entry.name;
        if (entry.kind === 'directory') await walk(entry, path);
        else out[path] = await (await entry.getFile()).text();
      }
    };
    if (window.__opfsDir) await walk(window.__opfsDir, '');
    return out;
  })()`)
}

async function installFsaWriteSpy(client) {
  await client.evaluate(`(() => {
    if (window.__fsaSpyInstalled) {
      window.__fsaSpy = { createWritable: 0, showDirectoryPicker: 0 };
      return true;
    }
    window.__fsaSpyInstalled = true;
    window.__fsaSpy = { createWritable: 0, showDirectoryPicker: 0 };
    if (typeof window.showDirectoryPicker === 'function') {
      const origPicker = window.showDirectoryPicker.bind(window);
      window.showDirectoryPicker = async (...args) => {
        window.__fsaSpy.showDirectoryPicker += 1;
        return origPicker(...args);
      };
    }
    if (typeof FileSystemFileHandle !== 'undefined' && FileSystemFileHandle.prototype.createWritable) {
      const origCreate = FileSystemFileHandle.prototype.createWritable;
      FileSystemFileHandle.prototype.createWritable = function (...args) {
        window.__fsaSpy.createWritable += 1;
        return origCreate.apply(this, args);
      };
    }
    return true;
  })()`)
}

async function readFsaSpy(client) {
  return client.evaluate(`window.__fsaSpy || { createWritable: 0, showDirectoryPicker: 0 }`)
}

async function clickCenter(client, selector, label) {
  const rect = await client.evaluate(`(() => {
    const el = document.querySelector(${JSON.stringify(selector)});
    if (!el) return null;
    el.scrollIntoView({ block: 'center', inline: 'center' });
    const r = el.getBoundingClientRect();
    return { x: r.left + r.width / 2, y: r.top + r.height / 2, width: r.width, height: r.height };
  })()`)
  if (!rect || rect.width <= 0 || rect.height <= 0) {
    throw new Error(`找不到可见元素：${label} (${selector})`)
  }
  await client.send('Input.dispatchMouseEvent', { type: 'mouseMoved', x: rect.x, y: rect.y })
  await client.send('Input.dispatchMouseEvent', { type: 'mousePressed', x: rect.x, y: rect.y, button: 'left', buttons: 1, clickCount: 1 })
  await client.send('Input.dispatchMouseEvent', { type: 'mouseReleased', x: rect.x, y: rect.y, button: 'left', buttons: 0, clickCount: 1 })
}

async function readSyncPanelSnapshot(client) {
  return client.evaluate(`(() => {
    const panel = document.querySelector('.sync-panel');
    if (!panel) return null;
    const dialog = document.querySelector('.sync-executor-confirm-dialog');
    return {
      btnText: panel.querySelector('.sync-btn-label')?.textContent.trim() ?? '',
      btnBusy: Boolean(panel.querySelector('.sync-btn.is-busy')),
      targetText: panel.querySelector('.sync-target')?.textContent.trim() ?? '',
      statusText: panel.querySelector('.sync-status-text')?.textContent.trim() ?? '',
      executorClass: panel.querySelector('.sync-panel-executor')?.className ?? '',
      executorLabel: panel.querySelector('.sync-executor-label')?.textContent.trim() ?? '',
      switchBackText: panel.querySelector('.sync-panel-executor .sync-hint-action')?.textContent.trim() ?? '',
      errorText: panel.querySelector('.sync-panel-error')?.textContent.trim() ?? '',
      progressLabel: panel.querySelector('.sync-bar-label')?.textContent.trim() ?? '',
      progressCount: panel.querySelector('.sync-bar-count')?.textContent.trim() ?? '',
      progressDetail: panel.querySelector('.sync-bar-detail')?.textContent.trim() ?? '',
      rowsCount: panel.querySelectorAll('.sync-progress-row').length,
      dialogOpen: Boolean(dialog),
      dialogTitle: dialog?.querySelector('#sync-confirm-title')?.textContent.trim() ?? '',
      dialogText: dialog?.innerText.replace(/\\s+/g, ' ').trim() ?? '',
      dialogActions: [...(dialog?.querySelectorAll('.sync-dialog-btn') || [])].map(b => b.textContent.trim())
    };
  })()`)
}

function attachNetworkTracker(client) {
  const requests = []
  const byId = new Map()
  client.on('Network.requestWillBeSent', (ev) => {
    if (!ev?.requestId) return
    const item = {
      id: ev.requestId,
      method: ev.request?.method || '',
      url: ev.request?.url || '',
      encodedBytes: 0,
      status: null
    }
    byId.set(ev.requestId, item)
    requests.push(item)
  })
  client.on('Network.responseReceived', (ev) => {
    const item = byId.get(ev.requestId)
    if (item && ev.response) item.status = ev.response.status
  })
  client.on('Network.loadingFinished', (ev) => {
    const item = byId.get(ev.requestId)
    if (item) item.encodedBytes = Number(ev.encodedDataLength || 0)
  })
  return {
    snapshot: () => requests.map(r => ({ ...r })),
    mark: () => requests.length,
    since: (idx) => requests.slice(idx).map(r => ({ ...r }))
  }
}

async function prepareDaemonBinary(tempDir) {
  if (daemonExeArg) return daemonExeArg
  const targetExe = join(tempDir, 'labex-daemon.exe')
  await execFileAsync('go', ['build', '-o', targetExe, './cmd/labex-daemon'], {
    cwd: join(repoRoot, 'daemon')
  })
  return targetExe
}

function serverRootFromApi(apiUrl) {
  return apiUrl.replace(/\/api\/?$/, '')
}

async function main() {
  workRoot = await mkdtemp(join(tmpdir(), 'labex-s7-browser-'))
  const daemonAppData = join(workRoot, 'daemon-appdata')
  const daemonBindDir = join(workRoot, 'daemon-project-dir')
  const profileMain = join(workRoot, 'chrome-main')
  const profileDenied = join(workRoot, 'chrome-denied')
  await Promise.all([
    mkdir(daemonAppData, { recursive: true }),
    mkdir(daemonBindDir, { recursive: true }),
    mkdir(screenshotDir, { recursive: true })
  ])

  const daemonEnv = {
    ...process.env,
    LOCALAPPDATA: daemonAppData,
    USERPROFILE: daemonAppData
  }

  // 0. 准备测试账号、模型配置、3 个隔离项目与真实变更集
  const username = `s7_browser_${runId.slice(0, 12)}`
  const password = `S7!${runId.slice(0, 16)}a`
  const reg = await api('/auth/register', {
    method: 'POST',
    anonymous: true,
    body: { username, password, displayName: 'S7 Browser Acceptance' }
  })
  token = reg.token
  userInfo = reg.userInfo

  const cfg = await api('/student/model-configs', {
    method: 'POST',
    body: {
      configName: 'S7 Acceptance',
      provider: 'acceptance_scripted',
      modelName: 'acceptance-evidence',
      apiKey: 'acceptance-placeholder-not-a-secret',
      baseUrl: 'acceptance://scripted',
      maxTokens: 4096,
      contextWindowTokens: 32768,
      temperature: 0,
      isDefault: true,
      promptCacheKeyEnabled: false,
      reasoningEffort: 'medium',
      imageInputEnabled: false
    }
  })
  modelConfigId = cfg.configId

  const proj1 = (await api('/student/projects/empty', { method: 'POST', body: { projectName: `s7-browser-${runId.slice(0, 6)}` } })).projectId
  const proj2 = (await api('/student/projects/empty', { method: 'POST', body: { projectName: `s7-daemon-${runId.slice(0, 6)}` } })).projectId
  const proj3 = (await api('/student/projects/empty', { method: 'POST', body: { projectName: `s7-perm-${runId.slice(0, 6)}` } })).projectId

  await triggerScriptedChangeSet(proj1, '[acceptance:evidence]')
  await triggerScriptedChangeSet(proj3, '[acceptance:workspace-postcondition]')

  daemonExePath = await prepareDaemonBinary(workRoot)

  const chrome = await launchChrome({ port: debugPort, profileDir: profileMain })
  browserProcess = chrome.proc
  cdp = chrome.client
  const net = attachNetworkTracker(cdp)
  console.log(`\n=== S7 真实浏览器验收 (${chrome.browserVersion}) ===\n`)

  // ── 场景 1：只有浏览器可用（不装 daemon） ─────────────────────────
  await openReviewPanel(cdp, proj1)
  const s1Before = await readSyncPanelSnapshot(cdp)
  await capture(cdp, 's1-01-before-click.png')
  assert(!s1Before.executorLabel && !s1Before.switchBackText,
    '场景1-初始未开始时不误显示正在同步或切回入口',
    `btn=${s1Before.btnText} status=${s1Before.statusText} exec="${s1Before.executorLabel}"`)

  await installOpfsPicker(cdp, 's7-opfs-s1')
  await clickCenter(cdp, '.sync-btn', '场景1同步按钮')
  await waitFor(async () => {
    const snap = await readSyncPanelSnapshot(cdp)
    return snap && !snap.btnBusy && snap.statusText.includes('已完成') ? snap : null
  }, '场景1浏览器同步完成')
  const s1After = await readSyncPanelSnapshot(cdp)
  const s1ShotDone = await capture(cdp, 's1-02-browser-degraded-done.png')
  const s1Files = await readOpfsFiles(cdp)
  const s1PickerCalls = await cdp.evaluate('window.__pickerCalls')

  assert(s1PickerCalls === 1, '场景1-触发目录选择器1次', `pickerCalls=${s1PickerCalls}`)
  assert(s1After.btnText === '同步到本地', '场景1-选完目录后按钮变为「同步到本地」', `btn="${s1After.btnText}"`)
  assert(s1After.executorLabel === '当前使用浏览器同步（较慢）',
    '场景1-面板显示「当前使用浏览器同步（较慢）」',
    `actual="${s1After.executorLabel}"`)
  assert(s1After.statusText.includes('已完成') && Boolean(s1Files['package.json']),
    '场景1-同步完成且真实写入 OPFS',
    `status="${s1After.statusText}" files=${Object.keys(s1Files).join(',')} shot=${s1ShotDone}`)

  // ── 场景 2：两者都可用、首次使用（真实 labex-daemon） ──────────────
  const pairRes = await api('/devices/pair-code', { method: 'POST', body: {} })
  await execFileAsync(daemonExePath, ['pair', '--server', serverRootFromApi(apiBase), '--code', pairRes.code], { env: daemonEnv })
  const devices = await api('/devices')
  pairedDeviceId = devices[0]?.deviceId
  assert(Boolean(pairedDeviceId), 'daemon 配对注册成功', `deviceId=${pairedDeviceId}`)
  await api(`/devices/${encodeURIComponent(pairedDeviceId)}/confirm`, { method: 'POST', body: {} })

  const daemonLogs = []
  daemonProcess = spawn(daemonExePath, [
    'run', '--server', serverRootFromApi(apiBase), '--bind', `${proj2}=${daemonBindDir}`
  ], { env: daemonEnv, windowsHide: true })
  daemonProcess.stdout.on('data', d => daemonLogs.push(d.toString()))
  daemonProcess.stderr.on('data', d => daemonLogs.push(d.toString()))

  await waitFor(async () => {
    const avail = await api(`/sync/${proj2}/device-availability`)
    return avail?.available && avail?.online
  }, 'daemon 上线')

  // 先让 daemon 启动对账结束，再由 Agent 在云端生成待同步变更，模拟桌面端已在线后用户点击同步的真实流程。
  await delay(600)
  await triggerScriptedChangeSet(proj2, '[acceptance:evidence]')

  await openReviewPanel(cdp, proj2)
  await installFsaWriteSpy(cdp)
  const s2Initial = await readSyncPanelSnapshot(cdp)
  assert(s2Initial.btnText === '同步到本地', '场景2-daemon在线时按钮显示「同步到本地」', `btn=${s2Initial.btnText}`)

  const netMarkBeforeS2 = net.mark()
  await clickCenter(cdp, '.sync-btn', '场景2同步按钮')
  const s2Dialog = await waitFor(async () => {
    const snap = await readSyncPanelSnapshot(cdp)
    return snap?.dialogOpen ? snap : null
  }, '场景2页面内确认弹窗')
  const s2ShotConfirm = await capture(cdp, 's2-01-inpage-confirm.png')
  assert(
    s2Dialog.dialogTitle === '选择同步方式'
      && s2Dialog.dialogText.includes('检测到桌面端在线'),
    '场景2-弹出非阻塞页面内确认组件',
    `title="${s2Dialog.dialogTitle}" actions=[${s2Dialog.dialogActions.join(', ')}] shot=${s2ShotConfirm}`
  )

  // 点击确认「使用桌面端同步」，紧接着高频采样观察「正在同步…」与进度条 done/total
  let sawRunningLabel = false
  let runningShotTaken = false
  let sawDoneOverTotal = false
  let doneTotalText = ''
  await clickCenter(cdp, '.sync-executor-confirm-dialog [data-action="daemon"]', '使用桌面端同步')

  const sampleDeadline = Date.now() + 20000
  while (Date.now() < sampleDeadline) {
    const snap = await readSyncPanelSnapshot(cdp)
    if (snap?.executorLabel === '正在同步…') {
      sawRunningLabel = true
      if (!runningShotTaken) {
        await capture(cdp, 's2-02-daemon-running.png')
        runningShotTaken = true
      }
    }
    if (/^\d+\s*\/\s*\d+$/.test(snap?.progressCount || '')) {
      sawDoneOverTotal = true
      doneTotalText = snap.progressCount
    }
    if (snap && !snap.btnBusy && snap.statusText.includes('已完成') && sawDoneOverTotal) {
      break
    }
    await delay(30)
  }

  const s2Final = await readSyncPanelSnapshot(cdp)
  const s2ShotDone = await capture(cdp, 's2-03-daemon-done-progress.png')
  const s2DiskFiles = await readdir(daemonBindDir)
  const s2NetCalls = net.since(netMarkBeforeS2)
  const s2FsaSpy = await readFsaSpy(cdp)

  const feedOrDownloadCalls = s2NetCalls.filter(r =>
    r.url.includes('/changes/feed') || r.url.includes('/sync/delivery') || r.url.includes('/sync/download')
  )
  const daemonSyncRequests = s2NetCalls.filter(r =>
    r.url.includes(`/sync/${proj2}/pull`) || r.url.includes(`/sync/${proj2}/status`)
  )
  const totalSyncBytes = daemonSyncRequests.reduce((sum, r) => sum + r.encodedBytes, 0)

  assert(sawRunningLabel, '场景2-确认后面板显示「正在同步…」', `runningShot=${runningShotTaken}`)
  assert(sawDoneOverTotal && s2Final.statusText.includes('已完成'),
    '场景2-进度条显示 done/total 且同步完成',
    `progressCount="${doneTotalText}" label="${s2Final.progressLabel}" status="${s2Final.statusText}" shot=${s2ShotDone}`)
  assert(s2DiskFiles.includes('package.json') && s2DiskFiles.includes('acceptance-evidence.test.cjs'),
    '场景2-daemon 真实把文件写到绑定磁盘目录',
    `diskFiles=${s2DiskFiles.join(',')}`)
  assert(s2FsaSpy.createWritable === 0 && s2FsaSpy.showDirectoryPicker === 0,
    '场景2-走 daemon 路径时浏览器零调用 FSA 写盘/选目录 API',
    JSON.stringify(s2FsaSpy))
  assert(feedOrDownloadCalls.length === 0 && daemonSyncRequests.length >= 2,
    '场景2-Network 面板未拉取 /changes/feed 或整包内容',
    `pull+status=${daemonSyncRequests.length}, bytes=${totalSyncBytes}, feedOrDownload=${feedOrDownloadCalls.length}`)

  // ── 场景 3：daemon 掉线后再次点击 ──────────────────────────────
  // 制造第 2 批待同步变更，然后杀掉 daemon
  await triggerScriptedChangeSet(proj2, '[acceptance:workspace-postcondition]')
  daemonProcess.kill('SIGKILL')
  daemonProcess = null
  await waitFor(async () => {
    const avail = await api(`/sync/${proj2}/device-availability`)
    return avail?.available === true && avail?.online === false
  }, 'daemon 掉线回落')

  await installFsaWriteSpy(cdp)
  const netMarkBeforeS3 = net.mark()
  await clickCenter(cdp, '.sync-btn', '场景3同步按钮')

  const s3Dialog = await waitFor(async () => {
    const snap = await readSyncPanelSnapshot(cdp)
    return snap?.dialogOpen ? snap : null
  }, '场景3掉线切换确认弹窗')
  const s3ShotConfirm = await capture(cdp, 's3-01-offline-must-confirm.png')
  const s3SpyAtPrompt = await readFsaSpy(cdp)
  const s3FeedAtPrompt = net.since(netMarkBeforeS3).filter(r => r.url.includes('/changes/feed'))

  assert(
    s3Dialog.dialogText.includes('桌面端已离线') && s3Dialog.dialogText.includes('改用浏览器写盘'),
    '场景3-daemon 掉线后必现「需要改用浏览器」确认且未静默切换',
    `title="${s3Dialog.dialogTitle}" actions=[${s3Dialog.dialogActions.join(', ')}] shot=${s3ShotConfirm}`
  )
  assert(s3SpyAtPrompt.createWritable === 0 && s3SpyAtPrompt.showDirectoryPicker === 0 && s3FeedAtPrompt.length === 0,
    '场景3-确认前零写盘、零目录弹窗、零拉取 feed',
    JSON.stringify({ fsa: s3SpyAtPrompt, feedCalls: s3FeedAtPrompt.length }))

  // 先点「取消」，确认不执行浏览器同步
  await clickCenter(cdp, '.sync-executor-confirm-dialog [data-action="cancel"]', '场景3取消切换')
  await waitFor(async () => !(await readSyncPanelSnapshot(cdp))?.dialogOpen, '场景3弹窗关闭')
  const s3AfterCancel = await readSyncPanelSnapshot(cdp)
  assert(!s3AfterCancel.btnBusy && s3AfterCancel.executorLabel !== '当前使用浏览器同步（较慢）',
    '场景3-拒绝切换后不静默降级写盘',
    `exec="${s3AfterCancel.executorLabel}"`)

  // 再点一次同步，安装 OPFS picker 后确认「改用浏览器写盘」
  await installOpfsPicker(cdp, 's7-opfs-s3')
  await clickCenter(cdp, '.sync-btn', '场景3再次点同步')
  await waitFor(async () => (await readSyncPanelSnapshot(cdp))?.dialogOpen, '场景3确认弹窗重现')
  await clickCenter(cdp, '.sync-executor-confirm-dialog [data-action="browser"]', '改用浏览器写盘')
  await waitFor(async () => {
    const snap = await readSyncPanelSnapshot(cdp)
    return snap && !snap.btnBusy && snap.executorLabel === '当前使用浏览器同步（较慢）' && snap.statusText.includes('已完成') ? snap : null
  }, '场景3确认改用浏览器后完成同步')
  const s3AfterBrowser = await readSyncPanelSnapshot(cdp)
  const s3ShotDone = await capture(cdp, 's3-02-browser-after-confirm.png')
  const s3OpfsFiles = await readOpfsFiles(cdp)
  assert(Boolean(s3OpfsFiles['postcondition-acceptance.txt']),
    '场景3-用户显式确认改用浏览器后完成写盘',
    `exec="${s3AfterBrowser.executorLabel}" files=${Object.keys(s3OpfsFiles).join(',')} shot=${s3ShotDone}`)

  // 清理测试设备
  if (pairedDeviceId) {
    await api(`/devices/${encodeURIComponent(pairedDeviceId)}`, { method: 'DELETE', body: { reason: 's7-acceptance' } })
    pairedDeviceId = ''
  }

  // ── 扩展核查：真实 Chromium 拒绝 showDirectoryPicker 权限 ───────────
  await cdp.close()
  cdp = null
  browserProcess.kill()
  browserProcess = null
  await delay(300)

  const deniedChrome = await launchChrome({ port: debugPort + 1, profileDir: profileDenied, writeGuardBlocked: true })
  browserProcess = deniedChrome.proc
  cdp = deniedChrome.client

  await openReviewPanel(cdp, proj3)
  await clickCenter(cdp, '.sync-btn', '权限拒绝场景点击同步')
  const deniedSnap = await waitFor(async () => {
    const snap = await readSyncPanelSnapshot(cdp)
    return snap?.errorText ? snap : null
  }, '权限拒绝错误提示')
  const deniedShot = await capture(cdp, 's4-01-fsa-permission-denied.png')
  assert(
    deniedSnap.errorText.includes('未获得本地目录读写权限') && !deniedSnap.statusText.includes('已完成'),
    '扩展核查-真实 Chromium 拒绝 FSA 权限时 UI 明确报错而非静默失败',
    `error="${deniedSnap.errorText}" shot=${deniedShot}`
  )

  const failed = results.filter(r => !r.ok)
  console.log(`\n${'='.repeat(60)}`)
  console.log(failed.length === 0
    ? `✅ S7 真实浏览器验收全通过（${results.length} 项），截图目录：${screenshotDir}`
    : `❌ S7 真实浏览器验收未通过（${failed.length}/${results.length} 失败）`)
  return failed.length === 0
}

let ok = false
try {
  ok = await main()
} catch (error) {
  console.error(`\n✗ S7 浏览器验收异常：${error.stack || error.message}`)
  ok = false
} finally {
  try { daemonProcess?.kill('SIGKILL') } catch {}
  try { cdp?.close() } catch {}
  try { browserProcess?.kill() } catch {}
  if (pairedDeviceId && token) {
    await api(`/devices/${encodeURIComponent(pairedDeviceId)}`, { method: 'DELETE', body: { reason: 'cleanup' } }).catch(() => {})
  }
  await delay(300)
  if (workRoot) await rm(workRoot, { recursive: true, force: true }).catch(() => {})
  process.exitCode = ok ? 0 : 1
}
