import assert from 'node:assert/strict';
import fs from 'node:fs/promises';
import path from 'node:path';
import vm from 'node:vm';
import { fileURLToPath } from 'node:url';

const uiDir = path.dirname(fileURLToPath(import.meta.url));

export async function readUIFiles() {
  const [html, js, css] = await Promise.all([
    fs.readFile(path.join(uiDir, 'index.html'), 'utf8'),
    fs.readFile(path.join(uiDir, 'app.js'), 'utf8'),
    fs.readFile(path.join(uiDir, 'theme.css'), 'utf8'),
  ]);
  return { html, js, css };
}

class FakeElement {
  constructor(tagName, id = '', initialAttrs = '') {
    this.tagName = tagName.toUpperCase();
    this.id = id;
    this.className = '';
    this.textContent = '';
    this.href = '';
    this.hidden = /\bhidden\b/i.test(initialAttrs);
    this.disabled = /\bdisabled\b/i.test(initialAttrs);
    this.attributes = {};
    this.children = [];
    this.listeners = new Map();
  }

  get firstChild() {
    return this.children[0] || null;
  }

  appendChild(child) {
    this.children.push(child);
    return child;
  }

  removeChild(child) {
    const idx = this.children.indexOf(child);
    if (idx >= 0) this.children.splice(idx, 1);
    return child;
  }

  setAttribute(name, value) {
    this.attributes[name] = String(value);
  }

  getAttribute(name) {
    return Object.prototype.hasOwnProperty.call(this.attributes, name)
      ? this.attributes[name]
      : null;
  }

  removeAttribute(name) {
    delete this.attributes[name];
  }

  addEventListener(type, fn) {
    const list = this.listeners.get(type) || [];
    list.push(fn);
    this.listeners.set(type, list);
  }

  click() {
    if (this.disabled || this.hidden) return Promise.resolve();
    const list = this.listeners.get('click') || [];
    const results = [];
    for (const fn of list) {
      results.push(fn({ target: this, currentTarget: this, preventDefault() {} }));
    }
    return Promise.all(results).then(() => undefined);
  }

  collectText() {
    if (this.children.length === 0) return this.textContent;
    return [this.textContent, ...this.children.map((c) => c.collectText())]
      .filter(Boolean)
      .join(' | ');
  }
}

function parseElementsFromHTML(html) {
  const byId = new Map();
  const voidTags = new Set(['meta', 'link', 'input', 'br', 'hr', 'img', '!doctype']);
  const stack = [];
  const tokenRegex = /<\/?([a-zA-Z0-9!-]+)\b([^>]*)>|([^<]+)/g;
  let match;
  while ((match = tokenRegex.exec(html)) !== null) {
    if (match[3]) {
      const text = match[3].trim();
      if (text && stack.length > 0) {
        const textNode = new FakeElement('#text');
        textNode.textContent = text;
        stack[stack.length - 1].appendChild(textNode);
      }
      continue;
    }
    const rawTag = match[0];
    const tag = match[1].toLowerCase();
    const attrs = match[2] || '';
    if (rawTag.startsWith('</')) {
      while (stack.length > 0 && stack[stack.length - 1].tagName.toLowerCase() !== tag) {
        stack.pop();
      }
      if (stack.length > 0) stack.pop();
      continue;
    }
    const node = new FakeElement(tag, '', attrs);
    const idMatch = /\bid\s*=\s*"([^"]+)"/.exec(attrs);
    if (idMatch) {
      node.id = idMatch[1];
      byId.set(node.id, node);
    }
    if (stack.length > 0) stack[stack.length - 1].appendChild(node);
    if (!voidTags.has(tag) && !rawTag.endsWith('/>')) stack.push(node);
  }
  return byId;
}

export function createDeferred() {
  let resolve;
  let reject;
  const promise = new Promise((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

export function makeJSONResponse(status, body) {
  const payloadText = typeof body === 'string' ? body : JSON.stringify(body);
  return {
    ok: status >= 200 && status < 300,
    status,
    async json() {
      return JSON.parse(payloadText);
    },
    async text() {
      return payloadText;
    },
  };
}

export function baseSnapshot(overrides = {}) {
  return {
    daemonVersion: 'v1.2.3-test',
    os: 'linux',
    arch: 'amd64',
    stateDir: '/home/alice/.local/share/labex-agent',
    configPath: '/home/alice/.local/share/labex-agent/config.json',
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
  };
}

export function createFetchStub({
  capabilities = ['sync', 'shutdown'],
  session = capabilities ? () => makeJSONResponse(200, { authenticated: true, capabilities }) : null,
  status = () => makeJSONResponse(200, baseSnapshot()),
  sync,
  shutdown,
} = {}) {
  const reply = (handler, url, init) => (typeof handler === 'function' ? handler(url, init) : handler);
  return async (url, init) => {
    if (url === '/api/session' && session) return reply(session, url, init);
    if (url === '/api/sync' && sync) return reply(sync, url, init);
    if (url === '/api/shutdown' && shutdown) return reply(shutdown, url, init);
    if (url === '/api/status' && status) return reply(status, url, init);
    throw new Error(`unexpected fetch: ${url}`);
  };
}

export async function flushMicrotasks(rounds = 8) {
  for (let i = 0; i < rounds; i++) {
    await Promise.resolve();
  }
}

export async function bootUIApp({
  origin = 'http://127.0.0.1:43210',
  bootstrap = undefined,
  fetchImpl,
  initialTheme = null,
} = {}) {
  const { html, js, css } = await readUIFiles();
  const elements = parseElementsFromHTML(html);
  const storageWrites = [];
  const storageData = new Map();
  if (initialTheme) storageData.set('labex-tray-ui-theme', initialTheme);

  const timers = new Map();
  let nextTimerId = 1;
  const consoleLogs = [];
  const fetchCalls = [];

  const documentMock = {
    documentElement: new FakeElement('html'),
    getElementById(id) {
      return elements.get(id) || null;
    },
    createElement(tag) {
      return new FakeElement(tag);
    },
    get cookie() {
      throw new Error('app.js 不得直接读取 document.cookie');
    },
    set cookie(_v) {
      throw new Error('app.js 不得直接写入 document.cookie');
    },
  };

  const sandbox = {
    URL,
    Promise,
    JSON,
    Date,
    Array,
    Object,
    String,
    Boolean,
    Number,
    Error,
    RegExp,
    Math,
    console: {
      log: (...args) => consoleLogs.push(args.join(' ')),
      info: (...args) => consoleLogs.push(args.join(' ')),
      warn: (...args) => consoleLogs.push(args.join(' ')),
      error: (...args) => consoleLogs.push(args.join(' ')),
    },
    document: documentMock,
    location: {
      origin,
      href: origin + '/',
      search: '',
      hash: '',
    },
    localStorage: {
      getItem: (key) => (storageData.has(key) ? storageData.get(key) : null),
      setItem: (key, value) => {
        storageWrites.push({ key, value: String(value) });
        storageData.set(key, String(value));
      },
      removeItem: (key) => storageData.delete(key),
    },
    sessionStorage: new Proxy({}, {
      get() {
        throw new Error('禁止访问 sessionStorage');
      },
    }),
    indexedDB: new Proxy({}, {
      get() {
        throw new Error('禁止访问 indexedDB');
      },
    }),
    matchMedia: () => ({ matches: false }),
    setInterval: (fn, ms) => {
      const id = nextTimerId++;
      timers.set(id, { fn, ms });
      return id;
    },
    clearInterval: (id) => {
      timers.delete(id);
    },
    setTimeout: (fn) => {
      const id = nextTimerId++;
      timers.set(id, { fn, once: true });
      return id;
    },
    clearTimeout: (id) => {
      timers.delete(id);
    },
    fetch: async (url, init = {}) => {
      fetchCalls.push({ url: String(url), init });
      return fetchImpl(String(url), init);
    },
    confirm: () => {
      throw new Error('不得使用阻塞弹窗 window.confirm，应使用页面确认组件');
    },
  };
  sandbox.window = sandbox;
  sandbox.globalThis = sandbox;
  if (bootstrap !== undefined) {
    sandbox.__LABEX_UI_BOOTSTRAP__ = bootstrap;
  }

  vm.runInNewContext(js, sandbox, { filename: 'app.js' });
  await flushMicrotasks();

  return {
    html,
    js,
    css,
    sandbox,
    elements,
    el: (id) => {
      const found = elements.get(id);
      assert.ok(found, `index.html 缺少元素 #${id}`);
      return found;
    },
    fetchCalls,
    storageWrites,
    consoleLogs,
    activeTimerCount: () => timers.size,
    async tickPoll() {
      const snapshotTimers = Array.from(timers.values()).filter((t) => !t.once);
      for (const t of snapshotTimers) {
        t.fn();
      }
      await flushMicrotasks();
    },
  };
}
