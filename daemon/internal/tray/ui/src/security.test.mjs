// 静态安全约束：产物来源、危险 DOM API 与持久存储。
//
// 迁移自原 app_status.test.mjs 的第一条断言。CSP 是 default-src 'self'，
// 内联脚本与外联资源都会被拒绝；页面也不允许用 innerHTML 之类的方式拼 DOM，
// 或把状态写进 sessionStorage / IndexedDB / document.cookie。

import assert from 'node:assert/strict'
import test from 'node:test'
import { readdir, readFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const srcRoot = path.dirname(fileURLToPath(import.meta.url))
const uiRoot = path.resolve(srcRoot, '..')

const FORBIDDEN_APIS = [
  'innerHTML',
  'outerHTML',
  'insertAdjacentHTML',
  'document.write',
  'eval(',
  'new Function',
  'sessionStorage',
  'indexedDB',
  'document.cookie',
  'v-html',
  'target_device_id',
]

const isTestFile = (name) => name.endsWith('.test.mjs') || name === 'test_helpers.mjs'

async function collectSources(dir) {
  const out = []
  for (const entry of await readdir(dir, { withFileTypes: true })) {
    const full = path.join(dir, entry.name)
    if (entry.isDirectory()) {
      if (entry.name === 'assets') continue
      out.push(...(await collectSources(full)))
      continue
    }
    if (isTestFile(entry.name)) continue
    if (!/\.(js|mjs|vue|css|html)$/.test(entry.name)) continue
    out.push(full)
  }
  return out
}

test('源码不含危险 DOM 注入 API 与多余持久存储', async () => {
  const files = await collectSources(srcRoot)
  assert.ok(files.length > 0, '必须扫到源码文件')
  for (const file of files) {
    const text = await readFile(file, 'utf8')
    for (const forbidden of FORBIDDEN_APIS) {
      assert.equal(
        text.includes(forbidden),
        false,
        `${path.relative(uiRoot, file)} 不得包含 ${forbidden}`,
      )
    }
  }
})

test('入口页与源码不加载外联脚本或样式', async () => {
  const files = [path.join(uiRoot, 'index.html'), ...(await collectSources(srcRoot))]
  for (const file of files) {
    const text = await readFile(file, 'utf8')
    const rel = path.relative(uiRoot, file)
    assert.equal(
      /<script\b[^>]*\bsrc\s*=\s*["']?(?:https?:)?\/\//i.test(text),
      false,
      `${rel} 不得引用外联脚本`,
    )
    assert.equal(
      /<link\b[^>]*\bhref\s*=\s*["']?(?:https?:)?\/\//i.test(text),
      false,
      `${rel} 不得引用外联样式`,
    )
    assert.equal(
      /@import\s+url\(\s*["']?https?:/i.test(text),
      false,
      `${rel} 不得 @import 外联样式`,
    )
  }
})

test('入口页没有内联脚本与内联事件处理器', async () => {
  const html = await readFile(path.join(uiRoot, 'index.html'), 'utf8')
  assert.equal(
    /<script\b[^>]*>[\s\S]*\S[\s\S]*<\/script>/i.test(html),
    false,
    '禁止内联 script（CSP default-src self 会拒绝执行）',
  )
  assert.equal(/\son[a-z]+\s*=/i.test(html), false, '禁止内联事件处理器')
})

// 产物里的外联地址只允许出现在「不会被加载」的位置：Vue 的 SVG/MathML/xlink 命名空间字符串、
// 错误文档链接、占位符文案与 <a href> 导航链接都不会触发资源加载，CSP 也不拦导航。
// 真正要禁的是「会被加载的位置」与 CDN 主机名。
const CDN_HOSTS = /jsdelivr|unpkg|cdnjs|bootstrapcdn/i
const EXTERNAL_LOAD_PATTERNS = [
  /<script\b[^>]*\bsrc\s*=\s*["']?(?:https?:)?\/\//i,
  /<link\b[^>]*\bhref\s*=\s*["']?(?:https?:)?\/\//i,
  /@import\s+(?:url\(\s*)?["']?(?:https?:)?\/\//i,
  /\burl\(\s*["']?(?:https?:)?\/\//i,
  /\b(?:fetch|importScripts|import)\s*\(\s*["'`](?:https?:)?\/\//i,
  /\bimport\s+["'`](?:https?:)?\/\//i,
  /\bfrom\s*["'`](?:https?:)?\/\//i,
  /\bnew\s+Worker\s*\(\s*["'`](?:https?:)?\/\//i,
  /\bnew\s+URL\s*\(\s*["'`](?:https?:)?\/\//i,
]
const BLOB_WORKER_PATTERNS = [
  /new\s+Worker\s*\(\s*(?:URL\.)?createObjectURL/,
  /new\s+Worker\s*\(\s*["'`]blob:/,
]

const distRoot = path.join(uiRoot, 'dist')

async function collectDist(dir) {
  const out = []
  let entries
  try {
    entries = await readdir(dir, { withFileTypes: true })
  } catch (error) {
    assert.fail(`读不到构建产物 ${dir}（${error.code || error.message}）：先运行 npm run build`)
  }
  for (const entry of entries) {
    const full = path.join(dir, entry.name)
    if (entry.isDirectory()) {
      out.push(...(await collectDist(full)))
      continue
    }
    if (/\.(js|mjs|css|html)$/.test(entry.name)) out.push(full)
  }
  return out
}

test('构建产物不引用 CDN，也不在资源加载位置引用外部地址', async () => {
  const files = await collectDist(distRoot)
  assert.ok(files.length > 0, '必须扫到构建产物')

  for (const file of files) {
    const text = await readFile(file, 'utf8')
    const rel = path.relative(uiRoot, file)
    assert.equal(CDN_HOSTS.test(text), false, `${rel} 不得引用 CDN 主机`)
    for (const pattern of EXTERNAL_LOAD_PATTERNS) {
      assert.equal(pattern.test(text), false, `${rel} 不得从外部地址加载资源（${pattern}）`)
    }
  }
})

test('Monaco worker 是真实文件，产物里没有 blob worker', async () => {
  const files = await collectDist(distRoot)
  assert.ok(
    files.some((file) => /editor\.worker-[^/\\]+\.js$/.test(file)),
    '产物必须包含 editor.worker-*.js 真实文件',
  )
  for (const file of files) {
    const text = await readFile(file, 'utf8')
    const rel = path.relative(uiRoot, file)
    for (const pattern of BLOB_WORKER_PATTERNS) {
      assert.equal(pattern.test(text), false, `${rel} 不得用 blob worker（${pattern}）`)
    }
  }
})

test('样式为全部连接状态定义了状态色，未知状态不落到未定义 class', async () => {
  const css = await readFile(path.join(srcRoot, 'styles', 'theme.css'), 'utf8')
  for (const state of [
    'connected',
    'connecting',
    'unpaired',
    'pending',
    'retry',
    'revoked',
    'protocol',
    'error',
    'unknown',
  ]) {
    assert.equal(
      css.includes(`.status-pill.is-${state}`),
      true,
      `theme.css 必须定义 .status-pill.is-${state}`,
    )
  }
})
