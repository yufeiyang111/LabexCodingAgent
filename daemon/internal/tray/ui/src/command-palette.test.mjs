// 命令面板、菜单互斥、ConfirmDialog 与图标统一契约（批次一）。

import assert from 'node:assert/strict'
import test from 'node:test'
import { readFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { MENU_ACTIONS } from './composables/useMenuActions.js'
import { MENU_TITLES, itemsOf, menuActionId } from './composables/useMenuItems.js'
import {
  buildPaletteCommands,
  deriveMenuCommands,
  useCommandPalette,
} from './composables/useCommandPalette.js'

const srcRoot = path.dirname(fileURLToPath(import.meta.url))
const read = (rel) => readFile(path.join(srcRoot, rel), 'utf8')

const keyEvent = (overrides) => ({
  preventDefault() {},
  stopPropagation() {},
  ...overrides,
})

test('deriveMenuCommands 列出全部有实现的菜单项并附带菜单分组与快捷键', () => {
  const cmds = deriveMenuCommands()
  const expectedIds = []
  for (const title of MENU_TITLES) {
    for (const item of itemsOf(title.id)) {
      if (item.separator || item.submenu) continue
      const id = menuActionId(title.id, item.id)
      if (typeof MENU_ACTIONS[id] === 'function') expectedIds.push(id)
    }
  }
  assert.deepEqual(
    cmds.map((c) => c.id),
    expectedIds,
  )
  const saveAll = cmds.find((c) => c.id === 'file.saveAll')
  assert.equal(saveAll.label, '全部保存')
  assert.equal(saveAll.group, '文件')
  assert.equal(saveAll.accelerator, 'Ctrl+Shift+S')

  const revert = cmds.find((c) => c.id === 'file.revert')
  assert.equal(revert.label, '还原文件')
  assert.equal(revert.accelerator, '')
})

test('useCommandPalette 检索、方向键导航、Enter 执行并关闭、Escape 关闭与前置互斥回调', () => {
  let closedOther = 0
  let toggled = 0
  const palette = useCommandPalette({
    onBeforeOpen: () => {
      closedOther += 1
    },
    getExtraCommands: () => [
      { id: 'app.toggleActivityBar', label: '折叠侧边栏', group: '界面', accelerator: '', run: () => { toggled += 1 } },
    ],
  })

  const all = buildPaletteCommands([{ id: 'x.test', label: '测试动作', group: '界面', run: () => {} }])
  assert.ok(all.some((c) => c.id === 'x.test'))

  palette.open()
  assert.equal(palette.state.open, true)
  assert.equal(closedOther, 1)

  palette.setQuery('侧边栏')
  assert.equal(palette.results.value.length, 1)
  assert.equal(palette.results.value[0].id, 'app.toggleActivityBar')

  // 无筛选时验证上下键边界夹取与 Enter 执行
  palette.setQuery('')
  palette.onKeydown(keyEvent({ key: 'ArrowUp' }))
  assert.equal(palette.state.index, 0)
  palette.onKeydown(keyEvent({ key: 'ArrowDown' }))
  assert.equal(palette.state.index, 1)

  palette.setQuery('侧边栏')
  palette.onKeydown(keyEvent({ key: 'Enter' }))
  assert.equal(toggled, 1)
  assert.equal(palette.state.open, false)

  palette.open()
  palette.onKeydown(keyEvent({ key: 'Escape' }))
  assert.equal(palette.state.open, false)
})

test('App 与 WorkbenchView：Ctrl+Shift+P 互斥快速打开，复用 QuickOpenPanel，全局接线正确', async () => {
  const app = await read('App.vue')
  const view = await read('views/WorkbenchView.vue')
  const comp = await read('components/CommandPalette.vue')
  const quick = await read('components/QuickOpenPanel.vue')

  assert.match(app, /useCommandPalette/)
  assert.match(app, /<CommandPalette :palette="palette" \/>/)
  assert.match(app, /<ConfirmDialog \/>/)
  assert.match(app, /closeQuickOpen/)
  assert.match(app, /key === 'p'/)
  assert.match(app, /key === 's'/)
  assert.match(app, /saveAllDirty/)

  // Ctrl+P 与 Ctrl+Shift+P 互相关闭，不能同时打开。
  assert.match(view, /closeCommandPalette/)
  assert.match(comp, /QuickOpenPanel/)
  assert.match(comp, /row\.group/)
  assert.match(comp, /row\.label/)
  assert.match(comp, /row\.accelerator/)
  assert.match(quick, /<slot name="item"/)
})

test('图标集中规范：分组标题、引导条、纯图标按钮与空态用 AppIcon，文字按钮不加图标', async () => {
  for (const rel of [
    'views/SettingsView.vue',
    'components/PairingPanel.vue',
    'components/StoragePanel.vue',
    'components/DeviceCard.vue',
    'components/SyncPanel.vue',
    'components/StatsPanel.vue',
    'components/ExplorerToolbar.vue',
    'components/WorkbenchEmpty.vue',
    'views/DashboardView.vue',
  ]) {
    const src = await read(rel)
    assert.match(src, /<AppIcon\b/, `${rel} 必须使用 AppIcon`)
  }

  const dlg = await read('components/OpenFolderDialog.vue')
  assert.match(dlg, /<AppIcon name="close" \/>/)
  const browseBtn = dlg.slice(dlg.indexOf('@click="pickFolder"'), dlg.indexOf('</button>', dlg.indexOf('@click="pickFolder"')))
  assert.equal(/<(AppIcon|WorkspaceKindIcon|svg)\b/.test(browseBtn), false, '有文字按钮「浏览…」不得带图标')

  const picker = await read('components/WorkspacePicker.vue')
  const openBtn = picker.slice(picker.indexOf('@click="onOpenFolder"'), picker.indexOf('</button>', picker.indexOf('@click="onOpenFolder"')))
  assert.equal(/<(AppIcon|svg)\b/.test(openBtn), false, '有文字按钮「打开文件夹…」不得带图标')
})
