// 菜单栏契约：六个菜单与助记键、没有「运行 / 终端」、Escape 关闭、mouseenter 切换、
// 每个菜单项都有实现。
//
// useMenuItems / useMenuBar / useMenuActions 是纯逻辑，直接在 node 里驱动；
// .vue 只能读源码断言（node --test 不带 DOM）。

import assert from 'node:assert/strict'
import test from 'node:test'
import { readFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const srcRoot = path.dirname(fileURLToPath(import.meta.url))
const read = (rel) => readFile(path.join(srcRoot, rel), 'utf8')

const { MENU_ITEMS, MENU_TITLES, itemsOf, menuActionId } = await import(
  './composables/useMenuItems.js'
)
const { useMenuBar } = await import('./composables/useMenuBar.js')
const { MENU_ACTIONS } = await import('./composables/useMenuActions.js')

const newMenu = (calls = []) =>
  useMenuBar({
    getItems: (menuId) => itemsOf(menuId),
    getSubItems: () => [
      { id: 'recent:-1', label: 'local', disabled: false, folder: { id: -1 } },
      { id: 'recent:-2', label: 'gone', disabled: true, folder: { id: -2 } },
    ],
    onRun: (item) => {
      calls.push(item.id)
      return true
    },
  })

const keyEvent = (overrides) => ({
  preventDefault() {},
  stopImmediatePropagation() {},
  ...overrides,
})

test('六个菜单按 文件/编辑/选择/查看/转到/帮助 排列，助记键是 F/E/S/V/G/H', () => {
  assert.deepEqual(
    MENU_TITLES.map((menu) => menu.id),
    ['file', 'edit', 'selection', 'view', 'goto', 'help'],
  )
  assert.deepEqual(
    MENU_TITLES.map((menu) => menu.label),
    ['文件', '编辑', '选择', '查看', '转到', '帮助'],
  )
  assert.deepEqual(
    MENU_TITLES.map((menu) => menu.mnemonic),
    ['F', 'E', 'S', 'V', 'G', 'H'],
  )
})

test('没有「运行」与「终端」菜单：做不到的菜单不摆', () => {
  const text = JSON.stringify(MENU_TITLES) + JSON.stringify(MENU_ITEMS)
  assert.equal(/运行|终端/.test(text), false, '不得出现空菜单')
})

test('每个菜单项都有实现；动作表里也没有菜单里没有的项', () => {
  const known = new Set()
  for (const title of MENU_TITLES) {
    for (const item of itemsOf(title.id)) {
      if (item.separator) continue
      const id = menuActionId(title.id, item.id)
      known.add(id)
      // 「最近打开」是子菜单入口：它的动作是展开子菜单，由 useMenuBar.runItem 处理。
      if (item.submenu) continue
      assert.equal(typeof MENU_ACTIONS[id], 'function', `${id} 必须有实现`)
    }
  }
  for (const id of Object.keys(MENU_ACTIONS)) {
    assert.ok(known.has(id), `${id} 不在菜单里：删菜单项时必须一起删动作`)
  }
})

test('点击标题展开；mouseenter 只在已有菜单展开时切换', () => {
  const menu = newMenu()
  menu.toggle('file')
  assert.equal(menu.state.openId, 'file')

  menu.close()
  menu.onTitleEnter('edit')
  assert.equal(menu.state.openId, '', '没有菜单展开时 mouseenter 不做任何事')

  menu.toggle('file')
  menu.onTitleEnter('edit')
  assert.equal(menu.state.openId, 'edit', '已有菜单展开时切到相邻菜单')
})

test('Escape 关闭菜单；Alt+助记键打开对应菜单', () => {
  const menu = newMenu()
  menu.onKeydown(keyEvent({ altKey: true, key: 'f' }))
  assert.equal(menu.state.openId, 'file')

  menu.onKeydown(keyEvent({ key: 'Escape' }))
  assert.equal(menu.state.openId, '')

  menu.onKeydown(keyEvent({ altKey: true, key: 'h' }))
  assert.equal(menu.state.openId, 'help')

  // 带 Ctrl 的 Alt 组合键不归菜单栏。
  menu.close()
  menu.onKeydown(keyEvent({ altKey: true, ctrlKey: true, key: 'f' }))
  assert.equal(menu.state.openId, '')
})

test('方向键移动高亮，Enter 执行高亮项并关闭菜单', () => {
  const calls = []
  const menu = newMenu(calls)
  menu.toggle('selection')
  menu.onKeydown(keyEvent({ key: 'ArrowDown' }))
  assert.equal(menu.state.index, 0)
  menu.onKeydown(keyEvent({ key: 'Enter' }))
  assert.deepEqual(calls, ['selectAll'])
  assert.equal(menu.state.openId, '')
})

test('方向键跳过分隔线，停在第一个可执行项', () => {
  const menu = newMenu()
  menu.toggle('file')
  menu.onKeydown(keyEvent({ key: 'ArrowDown' }))
  assert.equal(menu.state.index, 0, '第一项是「新建文件」')
  menu.onKeydown(keyEvent({ key: 'ArrowDown' }))
  assert.equal(menu.state.index, 1, '第二项是「新建文件夹」')
  menu.onKeydown(keyEvent({ key: 'ArrowDown' }))
  assert.equal(menu.state.index, 3, '跳过分隔线，停在「打开文件夹…」')
  menu.onKeydown(keyEvent({ key: 'ArrowDown' }))
  assert.equal(menu.state.index, 4, '第五项是子菜单「最近打开」')
  menu.onKeydown(keyEvent({ key: 'ArrowRight' }))
  assert.equal(menu.state.submenu, 'recent')
  // 左移收回到父菜单。
  menu.onKeydown(keyEvent({ key: 'ArrowLeft' }))
  assert.equal(menu.state.submenu, '')
})

test('禁用项与分隔线不响应点击，键盘也不落在它们上面', () => {
  const calls = []
  const menu = newMenu(calls)
  menu.toggle('file')
  menu.runItem({ id: 'recent', label: '最近打开', submenu: 'recent' })
  assert.equal(menu.state.submenu, 'recent')
  menu.onKeydown(keyEvent({ key: 'ArrowDown' }))
  assert.equal(menu.state.subIndex, 0, '第一个可用项')
  menu.onKeydown(keyEvent({ key: 'ArrowDown' }))
  assert.equal(menu.state.subIndex, 0, '禁用项被跳过')

  const disabled = menu.list()[1]
  assert.equal(menu.runItem(disabled), false, '禁用项不得执行')
  assert.equal(menu.runItem({ separator: true }), false, '分隔线不得执行')
})

test('MenuBar.vue 渲染六个标题与面板，并把窗口按键与外部点击接上 useMenuBar', async () => {
  const bar = await read('components/MenuBar.vue')
  assert.match(bar, /MENU_TITLES/)
  assert.match(bar, /class="vsc-menubar"/)
  assert.match(bar, /class="vsc-menu-panel"/)
  assert.match(bar, /addEventListener\('keydown'/)
  assert.match(bar, /addEventListener\('mousedown'/)
  assert.match(bar, /currentZoom/, 'fixed 面板的坐标必须除以 zoom')
  assert.match(bar, /@mouseenter="onTitleEnter/)
  assert.match(bar, /class="vsc-menu-accel mono"/)
  assert.equal(/<AppIcon\b/.test(bar), false, 'VS Code 菜单元图标：不得给菜单加图标')
})

test('文件菜单重组后无占位项，accelerator 只出现在有监听的项上', () => {
  const fileIds = itemsOf('file').filter((x) => !x.separator).map((x) => x.id)
  assert.deepEqual(fileIds, [
    'newFile',
    'newFolder',
    'openFolder',
    'recent',
    'save',
    'saveAll',
    'revert',
    'closeEditor',
    'reopenEditor',
    'closeFolder',
  ])
  const all = MENU_TITLES.flatMap((t) => itemsOf(t.id)).filter((x) => !x.separator && !x.submenu)
  for (const item of all) {
    if (
      [
        'openFolder',
        'revert',
        'closeFolder',
        'theme',
        'zoomIn',
        'zoomOut',
        'zoomReset',
        'wordWrap',
        'minimap',
        'renderWhitespace',
        'editorFontSizeUp',
        'editorFontSizeDown',
        'editorFontSizeReset',
        'gotoLine',
        'about',
        'download',
      ].includes(item.id)
    ) {
      assert.equal(item.accelerator, undefined, `${item.id} 未接通快捷键，不得展示 accelerator`)
    }
  }
})
