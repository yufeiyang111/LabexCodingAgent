// Activity Bar：图标 + 文字标题，可折叠成只有图标的窄条，宽度带过渡动画。
//
// 两条契约：
//   1. 默认展开（用户要的是能看见文字），折叠是显式选择，状态落 localStorage；
//   2. 折叠是「宽度 + 透明度」过渡，不是 display 切换——后者没有可动画的中间态。
import assert from 'node:assert/strict'
import test from 'node:test'
import { readFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const srcRoot = path.dirname(fileURLToPath(import.meta.url))
const read = (rel) => readFile(path.join(srcRoot, rel), 'utf8')

let seq = 0
const freshModule = () => import(`./composables/useActivityBar.js?fresh=${++seq}`)

const fakeStorage = (initial = {}) => {
  const data = new Map(Object.entries(initial))
  return {
    data,
    getItem: (key) => (data.has(key) ? data.get(key) : null),
    setItem: (key, value) => data.set(key, String(value)),
    removeItem: (key) => data.delete(key),
  }
}

test('默认展开；折叠状态写入 localStorage，重开窗口读回', async () => {
  const m = await freshModule()
  const storage = fakeStorage()

  m.initActivityBar(storage)
  assert.equal(m.activityBarExpanded.value, true, '默认展开：用户要的是能看见文字')

  m.toggleActivityBar(storage)
  assert.equal(m.activityBarExpanded.value, false)
  assert.equal(storage.data.get(m.ACTIVITYBAR_KEY), 'rail')

  // 重新加载模块 = 重开窗口。
  const reopened = await freshModule()
  reopened.initActivityBar(storage)
  assert.equal(reopened.activityBarExpanded.value, false)

  reopened.toggleActivityBar(storage)
  assert.equal(storage.data.get(reopened.ACTIVITYBAR_KEY), 'expanded')
})

test('存储不可用或值非法时退回展开，不抛错', async () => {
  const m = await freshModule()

  const broken = {
    getItem() {
      throw new Error('denied')
    },
    setItem() {
      throw new Error('denied')
    },
  }
  assert.equal(m.readActivityBarExpanded(broken), true)
  m.initActivityBar(broken)
  assert.equal(m.activityBarExpanded.value, true)
  assert.doesNotThrow(() => m.toggleActivityBar(broken))

  const garbage = fakeStorage({ [m.ACTIVITYBAR_KEY]: 'nonsense' })
  assert.equal(m.readActivityBarExpanded(garbage), true, '只有 rail 才算折叠')
})

test('App.vue：三个页面都有文字标题，右下角是折叠开关', async () => {
  const app = await read('App.vue')

  assert.match(app, /class="vsc-activity-label"/)
  assert.match(app, /\{\{ page\.label \}\}/, '页面项必须渲染文字标题')
  assert.match(app, /vsc-activity-toggle/)
  // 落盘必须在脚本里：模板表达式只允许白名单全局对象，写 window.localStorage
  // 会被编译成 _ctx.window，点击时抛错（实机踩到过，点了没反应）。
  assert.match(app, /const onToggleActivityBar = \(\) => toggleActivityBar\(window\.localStorage\)/)
  assert.match(app, /@click="onToggleActivityBar"/)
  assert.equal(
    /@click="toggleActivityBar\(/.test(app),
    false,
    '模板里不得直接调用带 window 的函数',
  )
  assert.match(app, /initActivityBar\(window\.localStorage\)/)
  assert.match(app, /'is-rail': !activityBarExpanded/)
  // 折叠后仍要能无障碍读出页面名。
  assert.match(app, /:aria-label="page\.label"/)
  assert.match(app, /:aria-expanded="activityBarExpanded"/)
})

test('折叠是宽度 + 透明度过渡，不是 display 切换', async () => {
  const layout = await read('styles/vscode-layout.css')
  const motion = await read('styles/vscode-motion.css')

  // 网格列宽跟着 --vsc-activitybar-current 走，折叠态把它换成 rail 宽度。
  assert.match(layout, /grid-template-columns:\s*var\(--vsc-activitybar-current\)/)
  assert.match(layout, /\.vsc-app\.is-rail\s*\{[\s\S]*?--vsc-activitybar-current:\s*var\(--vsc-activitybar-width-rail\)/)

  // 文字用 max-width + opacity 收起；display: none 会让动画直接跳变。
  const label = /\.vsc-activitybar\.is-rail \.vsc-activity-label\s*\{([^}]*)\}/.exec(layout)
  assert.ok(label, '必须定义折叠态的文字标题')
  assert.match(label[1], /max-width:\s*0/)
  assert.match(label[1], /opacity:\s*0/)
  assert.equal(/display:\s*none/.test(label[1]), false, '不得用 display 切换文字标题')

  // 过渡真的存在，并且时长在动效文件的 200ms 上限内。
  assert.match(motion, /\.vsc-app\s*\{[\s\S]*?transition:\s*grid-template-columns 150ms/)
  assert.match(motion, /\.vsc-activity-label\s*\{[\s\S]*?max-width 150ms/)
  assert.match(motion, /\.vsc-activity-label\s*\{[\s\S]*?opacity 150ms/)
})

test('折叠态在 reduced-motion 下同样归零', async () => {
  const motion = await read('styles/vscode-motion.css')
  const media = motion.slice(motion.indexOf('@media (prefers-reduced-motion: reduce)'))
  assert.match(media, /\.vsc-activity-label/)
  assert.match(media, /\.vsc-app/)
})

test('展开态宽度可拖拽：夹取范围、拖拽中不落盘、松手才写', async () => {
  const m = await freshModule()
  const storage = fakeStorage()

  assert.equal(m.ACTIVITYBAR_WIDTH_DEFAULT, 180)
  assert.equal(m.ACTIVITYBAR_WIDTH_MIN, 140)
  assert.equal(m.ACTIVITYBAR_WIDTH_MAX, 320)
  assert.equal(m.ACTIVITYBAR_RAIL_WIDTH, 48)

  assert.equal(m.clampActivityBarWidth(200), 200)
  assert.equal(m.clampActivityBarWidth(100), 140)
  assert.equal(m.clampActivityBarWidth(999), 320)
  assert.equal(m.clampActivityBarWidth('abc'), 180)
  assert.equal(m.clampActivityBarWidth(null), 180)

  m.initActivityBar(storage)
  assert.equal(m.activityBarWidth.value, 180)

  // 拖拽中只改运行时值。
  m.applyActivityBarWidth(240)
  assert.equal(m.activityBarWidth.value, 240)
  assert.equal(storage.data.has(m.ACTIVITYBAR_WIDTH_KEY), false, '拖拽过程中不落盘')

  m.commitActivityBarWidth(storage)
  assert.equal(storage.data.get(m.ACTIVITYBAR_WIDTH_KEY), '240')

  const reopened = await freshModule()
  reopened.initActivityBar(storage)
  assert.equal(reopened.activityBarWidth.value, 240, '重开窗口读回拖过的宽度')
})

test('currentActivityBarWidth：折叠态固定窄条，不跟拖拽值', async () => {
  const m = await freshModule()
  assert.equal(m.currentActivityBarWidth(true, 260), 260)
  assert.equal(m.currentActivityBarWidth(false, 260), m.ACTIVITYBAR_RAIL_WIDTH)
  // 越界值也要夹取。
  assert.equal(m.currentActivityBarWidth(true, 10), m.ACTIVITYBAR_WIDTH_MIN)
})

test('源码：拖拽柄只在展开态渲染，拖拽期间关掉过渡', async () => {
  const app = await read('App.vue')
  const layout = await read('styles/vscode-layout.css')

  assert.match(app, /class="vsc-activitybar-resizer"/)
  assert.match(app, /v-if="activityBarExpanded"/, '折叠态不渲染拖拽柄')
  assert.match(app, /@mousedown="onBarResizerMouseDown"/)
  assert.match(app, /applyActivityBarWidth\(moveEvent\.clientX - left\)/)
  assert.match(app, /commitActivityBarWidth\(window\.localStorage\)/)
  // 宽度走内联变量：网格列宽只认 --vsc-activitybar-current。
  assert.match(app, /'--vsc-activitybar-current': `\$\{barWidth\}px`/)

  // 拖拽中不能有过渡：每帧插值会让指针与边框脱节。
  const resizing = /\.vsc-app\.is-resizing-bar,\s*\n\.vsc-app\.is-resizing-bar \.vsc-activity-label\s*\{([^}]*)\}/.exec(layout)
  assert.ok(resizing, '必须定义拖拽期间的过渡关闭规则')
  assert.match(resizing[1], /transition:\s*none/)
})

test('看板与设置页的区块标题带图标，图标全部来自 icons.js', async () => {
  const icons = await read('components/icons/icons.js')
  const dashboard = await read('views/DashboardView.vue')

  for (const name of ['folder', 'clock', 'sync', 'plug', 'file', 'gauge', 'storage', 'shield', 'chart', 'device', 'exit']) {
    assert.match(icons, new RegExp(`\\b${name}:`), `icons.js 必须导出 ${name}`)
  }
  assert.match(dashboard, /<AppIcon name="gauge" \/>/, '运行概况标题带图标')
  assert.match(dashboard, /<AppIcon name="folder" \/>/, '绑定目录标题带图标')
  assert.match(dashboard, /<AppIcon :name="row\.icon" \/>/, '运行概况每行带图标')
})
