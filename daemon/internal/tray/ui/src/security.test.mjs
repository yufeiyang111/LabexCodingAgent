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
