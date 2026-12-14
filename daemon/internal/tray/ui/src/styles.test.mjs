// VS Code 视觉语言的结构约束：三份 CSS 的职责划分、两套主题的关键变量、关键尺寸与「无圆角无阴影」。
//
// 读源码断言：node --test 不带 DOM，CSS 也无法在 node 里求值。
// 这些是视觉契约：改配色或改尺寸必须先改这里，再改样式。

import assert from 'node:assert/strict'
import test from 'node:test'
import { readFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const srcRoot = path.dirname(fileURLToPath(import.meta.url))
const read = (rel) => readFile(path.join(srcRoot, rel), 'utf8')

const CSS_FILES = [
  'styles/vscode-tokens.css',
  'styles/vscode-layout.css',
  'styles/vscode-dashboard.css',
  'styles/workbench.css',
  'styles/vscode-editor.css',
  'styles/vscode-empty.css',
  'styles/vscode-explorer.css',
  'styles/vscode-search.css',
  'styles/vscode-motion.css',
  'styles/vscode-menu.css',
  'styles/vscode-menubar.css',
  'styles/vscode-picker.css',
  'styles/vscode-dialog.css',
  'styles/vscode-icons.css',
]

// 两套主题都必须定义的配色变量（Dark Modern / Light Modern）。
const COLOR_VARS = [
  '--vsc-activitybar-bg',
  '--vsc-activitybar-fg',
  '--vsc-activitybar-inactive',
  '--vsc-activitybar-active-border',
  '--vsc-sidebar-bg',
  '--vsc-sidebar-fg',
  '--vsc-editor-bg',
  '--vsc-editor-fg',
  '--vsc-tabs-bg',
  '--vsc-tab-active-bg',
  '--vsc-tab-active-fg',
  '--vsc-tab-inactive-fg',
  '--vsc-tab-active-border-top',
  '--vsc-statusbar-bg',
  '--vsc-statusbar-fg',
  '--vsc-border',
  '--vsc-list-hover',
  '--vsc-list-active',
  '--vsc-list-inactive',
  '--vsc-overlay-bg',
  '--vsc-overlay-border',
  '--vsc-overlay-backdrop',
  '--vsc-accent',
  '--vsc-accent-hover',
  '--vsc-accent-fg',
  '--vsc-warn-fg',
  '--vsc-warn-bg',
  '--vsc-warn-border',
  '--vsc-ok-fg',
  '--vsc-ok-bg',
  '--vsc-ok-border',
  '--vsc-row-current-bg',
]

// 关键尺寸（来源见设计 §3 的 VS Code 常量表）。
const SIZE_VARS = [
  ['--vsc-menubar-height', '30px'],
  // Activity Bar 现在有文字标题：展开 180px，折叠成只有图标的 48px 窄条。
  ['--vsc-activitybar-width', '180px'],
  ['--vsc-activitybar-width-rail', '48px'],
  ['--vsc-activitybar-label-width', '112px'],
  ['--vsc-activitybar-icon-offset', '16px'],
  ['--vsc-activitybar-item-height', '40px'],
  ['--vsc-sidebar-width', '300px'],
  ['--vsc-tab-height', '35px'],
  ['--vsc-statusbar-height', '22px'],
  ['--vsc-tree-row-height', '22px'],
  ['--vsc-tree-font-size', '13px'],
  ['--vsc-tab-font-size', '13px'],
  ['--vsc-statusbar-font-size', '12px'],
  ['--vsc-tree-indent', '8px'],
  ['--vsc-scrollbar-width', '10px'],
]

const blockOf = (text, selector) => {
  const match = new RegExp(`${selector}\\s*\\{([^}]*)\\}`).exec(text)
  return match ? match[1] : ''
}

const valueOf = (block, name) => {
  const match = new RegExp(`${name}:\\s*([^;]+);`).exec(block)
  return match ? match[1].trim() : ''
}

test('样式文件存在且都由入口引入', async () => {
  const main = await read('main.js')
  for (const rel of CSS_FILES) {
    const css = await read(rel)
    assert.ok(css.trim().length > 0, `${rel} 不能是空文件`)
    assert.match(main, new RegExp(rel.replace('/', '\\/')), `main.js 必须引入 ${rel}`)
  }
  assert.match(main, /styles\/theme\.css/, '既有 theme.css 变量体系必须保留')
})

test('两套主题都定义了全部关键配色变量', async () => {
  const tokens = await read('styles/vscode-tokens.css')
  const light = blockOf(tokens, ':root')
  const dark = blockOf(tokens, "html\\[data-theme='dark'\\]")
  assert.notEqual(light, '', '必须存在 :root（Light Modern）变量块')
  assert.notEqual(dark, '', "必须存在 html[data-theme='dark']（Dark Modern）变量块")
  for (const name of COLOR_VARS) {
    assert.notEqual(valueOf(light, name), '', `Light Modern 必须定义 ${name}`)
    assert.notEqual(valueOf(dark, name), '', `Dark Modern 必须定义 ${name}`)
  }
})

test('Dark Modern 与 Light Modern 的底色是 VS Code 的值', async () => {
  const tokens = await read('styles/vscode-tokens.css')
  const light = blockOf(tokens, ':root')
  const dark = blockOf(tokens, "html\\[data-theme='dark'\\]")
  assert.equal(valueOf(dark, '--vsc-activitybar-bg'), '#181818')
  assert.equal(valueOf(dark, '--vsc-sidebar-bg'), '#181818')
  assert.equal(valueOf(dark, '--vsc-editor-bg'), '#1f1f1f')
  assert.equal(valueOf(dark, '--vsc-tabs-bg'), '#181818')
  assert.equal(valueOf(dark, '--vsc-statusbar-bg'), '#181818')
  assert.equal(valueOf(dark, '--vsc-border'), '#2b2b2b')
  assert.equal(valueOf(light, '--vsc-activitybar-bg'), '#f8f8f8')
  assert.equal(valueOf(light, '--vsc-sidebar-bg'), '#f8f8f8')
  assert.equal(valueOf(light, '--vsc-editor-bg'), '#ffffff')
  assert.equal(valueOf(light, '--vsc-tabs-bg'), '#f8f8f8')
  assert.equal(valueOf(light, '--vsc-statusbar-bg'), '#f8f8f8')
  assert.equal(valueOf(light, '--vsc-border'), '#e5e5e5')
  // 激活指示条与激活标签顶线在两套主题里都是同一个蓝。
  assert.equal(valueOf(dark, '--vsc-activitybar-active-border'), '#0078d4')
  assert.equal(valueOf(light, '--vsc-activitybar-active-border'), '#0078d4')
  assert.equal(valueOf(dark, '--vsc-tab-active-border-top'), '#0078d4')
  assert.equal(valueOf(light, '--vsc-tab-active-border-top'), '#0078d4')
})

test('主题绑定沿用 data-theme 与 prefers-color-scheme，不新增第二套开关', async () => {
  const tokens = await read('styles/vscode-tokens.css')
  assert.match(tokens, /@media\s*\(\s*prefers-color-scheme:\s*dark\s*\)/)
  assert.match(tokens, /html:not\(\[data-theme='light'\]\)/)
  assert.match(tokens, /html\[data-theme='dark'\]/)
  assert.equal(
    /html\[data-theme='light'\]\s*\{/.test(tokens),
    false,
    '不得新增 html[data-theme="light"] 规则：浅色是 :root 默认值',
  )
  // 不得出现第二套主题机制（class 切换、data 属性别名、JS 注入）。
  assert.equal(/\.dark\b|\.light\b|data-vsc-theme/.test(tokens), false)
})

test('关键尺寸是 VS Code 的值', async () => {
  const tokens = await read('styles/vscode-tokens.css')
  const root = blockOf(tokens, ':root')
  for (const [name, value] of SIZE_VARS) {
    assert.equal(valueOf(root, name), value, `${name} 必须是 ${value}`)
  }
})

test('工作台外壳没有圆角与阴影', async () => {
  for (const rel of CSS_FILES) {
    const css = await read(rel)
    for (const match of css.matchAll(/border-radius:\s*([^;}]+)/g)) {
      const value = match[1].trim()
      assert.match(value, /^(0(px|%)?\s*)+$/, `${rel} 不得出现非零圆角：${value}`)
    }
    assert.equal(/box-shadow/.test(css), false, `${rel} 不得出现阴影`)
  }
})

test('编辑器区不再写死高度，也没有边框', async () => {
  const css = await read('styles/workbench.css')
  const editor = blockOf(css, '\\.wb-editor')
  assert.notEqual(editor, '', 'workbench.css 必须定义 .wb-editor')
  assert.equal(/(?<![-\w])height\s*:/.test(editor), false, '.wb-editor 不得写死高度，必须由 flex 撑满')
  assert.equal(/border(-radius)?\s*:/.test(editor), false, '.wb-editor 不得有边框与圆角')
  assert.match(editor, /flex:\s*1/, '.wb-editor 必须 flex 撑满')
  assert.equal(/480px/.test(css), false, 'workbench.css 不得再出现 480px 硬编码高度')
})

test('Activity Bar / Side Bar / Status Bar 的骨架在 layout 文件里', async () => {
  const layout = await read('styles/vscode-layout.css')
  for (const cls of [
    '.vsc-app',
    '.vsc-activitybar',
    '.vsc-activity-item',
    '.vsc-body',
    '.vsc-sidebar',
    '.vsc-sidebar-resizer',
    '.vsc-statusbar',
  ]) {
    assert.ok(layout.includes(cls), `vscode-layout.css 必须定义 ${cls}`)
  }
  // 激活指示条：左侧 2px 宽。
  const active = blockOf(layout, '\\.vsc-activity-item\\.is-active::before')
  assert.match(active, /width:\s*2px/)
  assert.match(active, /left:\s*0/)
  assert.match(active, /var\(--vsc-activitybar-active-border\)/)
  // 整页铺满且不整体滚动。高度写成 calc(100vh / var(--ui-zoom, 1))：
  // 菜单「查看 → 放大/缩小」给根元素加 CSS zoom 后 100vh 会被一起放大。
  const app = blockOf(layout, '\\.vsc-app')
  assert.match(app, /height:\s*(calc\(100vh|100vh)/)
  assert.match(app, /overflow:\s*hidden/)
})

test('样式文件都不超过 400 行', async () => {
  for (const rel of CSS_FILES) {
    const text = await read(rel)
    const lines = text.split('\n').length
    assert.ok(lines <= 400, `${rel} 行数 ${lines} 超过 400`)
  }
})

test('账户与登录弹窗样式（auth-modal.css / account-profile.css）独立启用平滑圆角与柔和聚焦，并守 400 行与动效规范', async () => {
  const main = await read('main.js')
  for (const rel of ['styles/auth-modal.css', 'styles/account-profile.css']) {
    const css = await read(rel)
    assert.match(main, new RegExp(rel.replace('/', '\\/')), `main.js 必须引入 ${rel}`)
    const lines = css.split('\n').length
    assert.ok(lines <= 400, `${rel} 行数 ${lines} 超过 400`)
    assert.match(css, /border-radius:/, `${rel} 应提供圆角样式`)
    assert.match(css, /@media\s*\(\s*prefers-reduced-motion:\s*reduce\s*\)/, `${rel} 必须支持 reduced-motion`)
    for (const match of css.matchAll(/(\d+)ms/g)) {
      assert.ok(Number(match[1]) <= 200, `${rel} 过渡时间不得超过 200ms：${match[0]}`)
    }
  }
})
