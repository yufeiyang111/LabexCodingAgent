// 测试用的纯工具：延迟对象、假响应、基准快照。
//
// 不含任何 DOM 或文件读取——状态层测试只需要这四样，
// 剩下的沙箱搭建在各自的测试文件里。

export function createDeferred() {
  let resolve
  let reject
  const promise = new Promise((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

export function makeJSONResponse(status, body) {
  const payloadText = typeof body === 'string' ? body : JSON.stringify(body)
  return {
    ok: status >= 200 && status < 300,
    status,
    async json() {
      return JSON.parse(payloadText)
    },
    async text() {
      return payloadText
    },
  }
}

export function baseSnapshot(overrides = {}) {
  return {
    daemonVersion: 'v1.2.3-test',
    os: 'linux',
    arch: 'amd64',
    stateDir: '/home/alice/.config/labex-agent',
    configPath: '/home/alice/.config/labex-agent/config.json',
    credentialLocation: 'Linux Secret Service',
    paired: true,
    pairedKnown: true,
    deviceId: 'dev-1',
    deviceName: 'workstation',
    serverUrl: 'https://labex.example.com',
    connectionState: 'connected',
    connectionLabel: '在线 · 已连接',
    connectionDetail: '',
    pendingCount: 0,
    pendingWorkspaces: [],
    syncing: false,
    lastSyncMessage: '空闲',
    capabilities: { sync: true, exec: false, ruleset: false },
    traySupported: false,
    bindings: [{ projectId: 42, localPath: '/home/alice/work/demo', cursor: 7 }],
    activeSyncs: [],
    recentSyncs: [],
    ...overrides,
  }
}

// installGlobals 搭一个够用的浏览器全局环境。
//
// 页面不得读写 cookie：这里让访问直接抛错，测试一旦碰到就会失败。
export function installGlobals({ origin = 'http://127.0.0.1:43210', bootstrap, fetchImpl } = {}) {
  const fetchCalls = []
  const html = {
    attributes: {},
    setAttribute(k, v) { this.attributes[k] = v },
    getAttribute(k) { return Object.prototype.hasOwnProperty.call(this.attributes, k) ? this.attributes[k] : null },
    removeAttribute(k) { delete this.attributes[k] },
  }
  const sandbox = {
    location: { origin, href: `${origin}/`, hash: '' },
    document: {
      documentElement: html,
      hidden: false,
      addEventListener() {},
      removeEventListener() {},
      get cookie() { throw new Error('页面不得读取 document.cookie') },
      set cookie(_v) { throw new Error('页面不得写入 document.cookie') },
    },
    localStorage: {
      data: new Map(),
      getItem(k) { return this.data.has(k) ? this.data.get(k) : null },
      setItem(k, v) { this.data.set(k, String(v)) },
      removeItem(k) { this.data.delete(k) },
    },
    matchMedia: () => ({ matches: false }),
    setInterval: () => 1,
    clearInterval: () => {},
    setTimeout: () => 1,
    clearTimeout: () => {},
    fetch: async (url, init = {}) => {
      fetchCalls.push({ url: String(url), init })
      return fetchImpl(String(url), init)
    },
  }
  sandbox.window = sandbox
  sandbox.globalThis = sandbox
  if (bootstrap !== undefined) sandbox.__LABEX_UI_BOOTSTRAP__ = bootstrap

  globalThis.location = sandbox.location
  globalThis.window = sandbox
  globalThis.document = sandbox.document
  globalThis.localStorage = sandbox.localStorage
  globalThis.matchMedia = sandbox.matchMedia
  globalThis.setInterval = sandbox.setInterval
  globalThis.clearInterval = sandbox.clearInterval
  globalThis.setTimeout = sandbox.setTimeout
  globalThis.clearTimeout = sandbox.clearTimeout
  globalThis.fetch = sandbox.fetch

  return { fetchCalls, sandbox, html }
}

export async function flushMicrotasks(rounds = 10) {
  for (let i = 0; i < rounds; i++) await Promise.resolve()
}

// freshStateModule 每次返回一个全新的 useDesktopState 模块实例。
//
// 状态层是模块级单例，测试之间必须隔离；用查询串绕开模块缓存即可。
let stateSeq = 0
export const freshStateModule = () =>
  import(`./composables/useDesktopState.js?fresh=${++stateSeq}`)
