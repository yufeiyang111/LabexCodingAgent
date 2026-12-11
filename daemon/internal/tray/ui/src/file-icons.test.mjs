// Seti 图标契约：映射表覆盖常见类型、字形与颜色、@font-face 同源、
// FileIcon 不再内联 SVG path。
//
// setiGlyphs.js 是纯数据、setiIcon.js 是纯查找，都可以直接 import 断言真实值。

import assert from 'node:assert/strict'
import test from 'node:test'
import { readFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const srcRoot = path.dirname(fileURLToPath(import.meta.url))
const repoRoot = path.resolve(srcRoot, '../../../../..')
const read = (rel) => readFile(path.join(srcRoot, rel), 'utf8')

const { SETI_BY_EXT, SETI_BY_LANG, SETI_BY_NAME, SETI_DEFAULT } = await import(
  './components/icons/setiGlyphs.js'
)
const { extensionChainOf, setiIconFor } = await import('./components/icons/setiIcon.js')

// 私有使用区：Seti 的字形都在 U+E000..U+F8FF。
const isPrivateUse = (code) => Number.isInteger(code) && code >= 0xe000 && code <= 0xf8ff

test('SETI_BY_EXT 覆盖常见扩展名，每个值是 [码点, 深色, 浅色]', () => {
  for (const ext of ['go', 'js', 'ts', 'json', 'md', 'css', 'py', 'java', 'yml', 'html', 'vue', 'txt']) {
    const value = SETI_BY_EXT[ext]
    assert.ok(value, `SETI_BY_EXT 必须有 .${ext}`)
    assert.equal(value.length, 3, `.${ext} 必须是 [码点, 深色, 浅色]`)
    assert.ok(isPrivateUse(value[0]), `.${ext} 的码点必须在私有使用区：${value[0]}`)
    assert.match(value[1], /^#[0-9a-fA-F]{6}$/, `.${ext} 的深色色值`)
    assert.match(value[2], /^#[0-9a-fA-F]{6}$/, `.${ext} 的浅色色值`)
  }
  assert.ok(isPrivateUse(SETI_DEFAULT[0]), '默认图标也必须在私有使用区')
  assert.ok(Object.keys(SETI_BY_NAME).length > 0, '文件名映射不能为空')
  assert.ok(Object.keys(SETI_BY_LANG).length > 0, '语言 id 映射不能为空')
})

test('颜色与 VS Code 的 Seti 一致：.go 青、.js 黄、.java 红、.json 黄、.md 蓝', () => {
  assert.equal(setiIconFor('main.go', true).color, '#519aba')
  assert.equal(setiIconFor('app.js', true).color, '#cbcb41')
  assert.equal(setiIconFor('Main.java', true).color, '#cc3e44')
  assert.equal(setiIconFor('data.json', true).color, '#cbcb41')
  assert.equal(setiIconFor('README.md', true).color, '#519aba')
})

test('浅色主题用另一套色值', () => {
  const dark = setiIconFor('main.go', true)
  const light = setiIconFor('main.go', false)
  assert.equal(dark.glyph, light.glyph, '字形不随主题变')
  assert.notEqual(dark.color, light.color, '色值必须随主题变')
})

test('扩展名从最长后缀试到最短，文件名优先于扩展名', () => {
  assert.deepEqual(extensionChainOf('a.spec.js'), ['spec.js', 'js'])
  assert.deepEqual(extensionChainOf('Makefile'), [])
  // spec.js 在表里，命中它而不是 js。
  assert.equal(setiIconFor('a.spec.js', true).glyph, String.fromCharCode(SETI_BY_EXT['spec.js'][0]))
  // 完整文件名优先：license 走文件名映射。
  assert.equal(setiIconFor('LICENSE', true).glyph, String.fromCharCode(SETI_BY_NAME.license[0]))
})

test('没有扩展名与未知类型落默认图标', () => {
  assert.equal(setiIconFor('notes.unknownext', true).glyph, String.fromCharCode(SETI_DEFAULT[0]))
  assert.equal(setiIconFor('Makefile', true).glyph, String.fromCharCode(SETI_DEFAULT[0]))
  assert.equal(setiIconFor('', true).glyph, String.fromCharCode(SETI_DEFAULT[0]))
})

test('@font-face 引用同源相对路径，不引 codicon', async () => {
  const css = await read('styles/vscode-icons.css')
  const face = /@font-face\s*\{([^}]*)\}/.exec(css)
  assert.ok(face, '必须定义 @font-face')
  assert.match(face[1], /src:\s*url\('\.\.\/assets\/seti\/seti\.woff'\)/)
  assert.equal(/https?:/.test(face[1]), false, '字体不得从外联地址加载')
  assert.equal(/codicon/i.test(css), false, '用的是 Seti，不是 codicon')
  assert.match(css, /\.seti-glyph/)
})

test('FileIcon 不再内联 SVG path，改成渲染 Seti 字形', async () => {
  const icon = await read('components/icons/FileIcon.vue')
  assert.equal(/<path\s+d=/.test(icon), false, '不得再手画 SVG 路径')
  assert.match(icon, /class="seti-glyph"/)
  assert.match(icon, /setiIconFor/)
})

test('文件夹图标是 VS Code 自带的深浅两套', async () => {
  const folder = await read('components/icons/FolderIcon.vue')
  for (const asset of ['folder-dark.svg', 'folder-light.svg', 'folder-open-dark.svg', 'folder-open-light.svg']) {
    assert.match(folder, new RegExp(asset.replace('.', '\\.')), `必须引用 ${asset}`)
  }
  const row = await read('components/FileTreeRow.vue')
  assert.match(row, /FolderIcon/)
  // 旧的手画文件夹图标不再被引用。
  assert.equal(/AppIcon/.test(row), false)
})

test('资产、许可证与生成脚本都在仓库里', async () => {
  const license = await readFile(path.join(srcRoot, 'assets/seti/LICENSE.txt'), 'utf8')
  assert.match(license, /Copyright \(c\) 2014 Jesse Weed/)
  assert.match(license, /Permission is hereby granted, free of charge/)
  const readme = await readFile(path.join(srcRoot, 'assets/seti/README.md'), 'utf8')
  assert.match(readme, /scripts\/build-seti-icons\.mjs/)
  const script = await readFile(path.join(repoRoot, 'scripts/build-seti-icons.mjs'), 'utf8')
  assert.match(script, /vs-seti-icon-theme\.json/)
  const notices = await readFile(path.join(repoRoot, 'THIRD_PARTY_NOTICES.md'), 'utf8')
  assert.match(notices, /Seti 文件图标字体/)
  assert.match(notices, /daemon\/internal\/tray\/ui\/src\/assets\/seti\//)
})
