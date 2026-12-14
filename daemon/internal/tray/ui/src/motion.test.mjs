// 动效契约：过渡覆盖的范围、时长上限与 reduced-motion 归零。
//
// 读源码断言：node --test 不带 DOM，CSS 也无法在 node 里求值。
// 新增的 transition 属性名必须出现在这里的断言里，避免以后被误删。

import assert from 'node:assert/strict'
import test from 'node:test'
import { readFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const srcRoot = path.dirname(fileURLToPath(import.meta.url))
const read = (rel) => readFile(path.join(srcRoot, rel), 'utf8')

const MOTION_FILE = 'styles/vscode-motion.css'
// 加载指示器是无限旋转，不是状态过渡：800ms 一圈是合理转速，
// 压到 200ms 会变成每秒 5 圈，看着是抖动而不是加载。
const SPINNER_KEYFRAMES = 'wb-spin'

const blockOf = (text, selector) => {
  const match = new RegExp(`${selector}\\s*\\{([^}]*)\\}`).exec(text)
  return match ? match[1] : ''
}

const durationsIn = (text) =>
  [...text.matchAll(/(\d+(?:\.\d+)?)ms/g)].map((match) => Number(match[1]))

test('过渡覆盖树行 / 标签 / 活动栏 / 状态栏，属性名钉死', async () => {
  const css = await read(MOTION_FILE)

  assert.match(blockOf(css, '\\.wb-tree-row'), /transition:\s*background-color/)
  assert.match(blockOf(css, '\\.wb-tree-row\\.is-active'), /transition:\s*background-color/)
  assert.match(blockOf(css, '\\.wb-tree-twisty'), /transition:\s*transform/)
  assert.match(blockOf(css, '\\.wb-tab'), /transition:[\s\S]*background-color[\s\S]*color/)
  assert.match(blockOf(css, '\\.vsc-activity-item'), /transition:\s*color/)
  assert.match(blockOf(css, '\\.vsc-activity-item::before'), /transition:\s*height/)
  assert.match(blockOf(css, '\\.vsc-status-item'), /transition:\s*background-color/)
})

test('chevron 旋转与子项淡入只做位移与透明度，不做高度动画', async () => {
  const css = await read(MOTION_FILE)

  assert.match(blockOf(css, '\\.wb-tree-row\\.is-expanded \\.wb-tree-twisty'), /rotate\(90deg\)/)
  assert.match(css, /@keyframes wb-row-fade-in/)
  assert.match(css, /opacity:\s*0/)
  assert.match(css, /opacity:\s*1/)
  assert.equal(
    /max-height|height:\s*auto/.test(css),
    false,
    '虚拟滚动下不得做高度动画',
  )
})

test('prefers-reduced-motion 存在并把时长归零', async () => {
  const css = await read(MOTION_FILE)
  const media = css.slice(css.indexOf('@media (prefers-reduced-motion: reduce)'))
  assert.notEqual(media, '', '必须存在 prefers-reduced-motion 归零块')
  assert.match(media, /transition-duration:\s*0ms/)
  assert.match(media, /animation-duration:\s*0ms/)
  for (const selector of ['\\.wb-tree-row', '\\.wb-tab', '\\.vsc-activity-item', '\\.wb-spinner']) {
    assert.match(media, new RegExp(selector), `归零块必须覆盖 ${selector}`)
  }
})

// 每个 @keyframes 的动画类都必须在归零块里出现。
//
// 只查「块里有 transition-duration: 0ms」不够：新加一条动画却忘了登记，
// 归零块照样存在，动画却仍然播。这里把 keyframes 名反查回使用它的选择器。
const KEYFRAME_USERS = {
  'wb-row-fade-in': '\\.wb-tree-row\\.is-fresh',
  'wb-tab-open': '\\.wb-tab\\.is-opening',
  'wb-menu-in': '\\.wb-menu',
  'wb-picker-in': '\\.vsc-picker',
  'wb-backdrop-in': '\\.vsc-dialog-backdrop',
  'wb-dialog-in': '\\.vsc-dialog',
  'wb-status-in': '\\.wb-status-message',
  'wb-empty-in': '\\.wb-empty',
  'wb-empty-icon-in': '\\.wb-empty-icon',
  'wb-spin': '\\.wb-spinner',
}

test('每个 @keyframes 都在 reduced-motion 块里被归零', async () => {
  const css = await read(MOTION_FILE)
  const media = css.slice(css.indexOf('@media (prefers-reduced-motion: reduce)'))

  const declared = [...css.matchAll(/@keyframes\s+([\w-]+)/g)].map((m) => m[1])
  assert.ok(declared.length >= 9, `keyframes 数量不对：${declared.join(',')}`)
  for (const name of declared) {
    assert.ok(
      Object.prototype.hasOwnProperty.call(KEYFRAME_USERS, name),
      `新增 @keyframes ${name} 必须同时在归零块登记它的选择器`,
    )
    assert.match(media, new RegExp(KEYFRAME_USERS[name]), `归零块必须覆盖 ${name} 的选择器`)
  }
})

test('菜单 / picker / 对话框 / 标签 / 状态栏 / 空态都有入场动画', async () => {
  const css = await read(MOTION_FILE)

  // 菜单：120ms，opacity + translateY(-2px)。
  assert.match(css, /@keyframes wb-menu-in[\s\S]*?translateY\(-2px\)/)
  assert.match(blockOf(css, '\\.wb-menu'), /animation:\s*wb-menu-in 120ms/)
  assert.match(blockOf(css, '\\.vsc-menu-panel'), /animation:\s*wb-menu-in 120ms/)

  // picker：挂在头部下沿，位移 4px。
  assert.match(css, /@keyframes wb-picker-in[\s\S]*?translateY\(-4px\)/)
  assert.match(blockOf(css, '\\.vsc-picker'), /animation:\s*wb-picker-in 120ms/)

  // 对话框：backdrop 100ms 淡入，dialog 120ms 位移。
  assert.match(blockOf(css, '\\.vsc-dialog-backdrop'), /animation:\s*wb-backdrop-in 100ms/)
  assert.match(blockOf(css, '\\.vsc-dialog'), /animation:\s*wb-dialog-in 120ms/)

  // 标签打开：100ms，位移 4px；只在数量增加时加类（见 EditorTabs.vue）。
  assert.match(css, /@keyframes wb-tab-open[\s\S]*?translateX\(-4px\)/)
  assert.match(blockOf(css, '\\.wb-tab\\.is-opening'), /animation:\s*wb-tab-open 100ms/)

  // 状态栏消息：100ms 淡入。
  assert.match(blockOf(css, '\\.wb-status-message'), /animation:\s*wb-status-in 100ms/)

  // 空态：150ms 淡入 + 图标 0.96 → 1（全项目唯一一处 scale）。
  assert.match(blockOf(css, '\\.wb-empty'), /animation:\s*wb-empty-in 150ms/)
  assert.match(css, /@keyframes wb-empty-icon-in[\s\S]*?scale\(0\.96\)/)
  assert.match(blockOf(css, '\\.wb-empty-icon'), /animation:\s*wb-empty-icon-in 150ms/)
  const scales = [...css.matchAll(/scale\(([\d.]+)\)/g)].map((m) => Number(m[1]))
  assert.deepEqual(scales, [0.96, 1], 'scale 只允许出现在空态图标上')
})

test('标签打开动画只加在「数量增加」的新标签上，切换标签不加', async () => {
  const tabs = await read('components/EditorTabs.vue')
  assert.match(tabs, /const added = count - prevCount/)
  assert.match(tabs, /if \(added <= 0\) return/)
  assert.match(tabs, /openingId\.value = last\.id/)
  assert.match(tabs, /'is-opening': tab\.id === openingId/)
})

test('所有过渡与淡入时长不超过 200ms', async () => {
  const css = await read(MOTION_FILE)
  // 加载指示器是无限旋转，不是状态过渡：800ms 一圈是合理转速，
  // 压到 200ms 会变成每秒 5 圈，看着是抖动而不是加载。
  const withoutSpinner = css
    .split('\n')
    .filter((line) => !line.includes(SPINNER_KEYFRAMES))
    .join('\n')

  const durations = durationsIn(withoutSpinner)
  assert.ok(durations.length > 0, '必须扫到时长')
  for (const value of durations) {
    assert.ok(value <= 200, `动效时长 ${value}ms 超过 200ms 上限`)
  }
})

test('加载指示器用 CSS keyframes 旋转，不用 SVG 动画库', async () => {
  const css = await read(MOTION_FILE)
  const spinner = await read('components/icons/SpinnerIcon.vue')
  assert.match(css, /@keyframes wb-spin/)
  assert.match(css, /animation:\s*wb-spin 800ms linear infinite/)
  assert.match(spinner, /class="wb-spinner"/)
  assert.equal(/<animate|animateTransform|\.animate\(/.test(spinner), false, '不得用 SVG 动画')
})

test('动画全部写进 CSS，没有 JS 驱动的动画', async () => {
  const motion = await read(MOTION_FILE)
  assert.match(motion, /@keyframes/)
  // 视图层不得用 requestAnimationFrame / Web Animations API 驱动过渡。
  for (const rel of ['views/WorkbenchView.vue', 'components/FileTree.vue', 'components/EditorTabs.vue']) {
    const text = await read(rel)
    assert.equal(
      /requestAnimationFrame|\.animate\(/.test(text),
      false,
      `${rel} 不得用 JS 驱动动画`,
    )
  }
})
