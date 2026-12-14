// Side Bar 头部与缺失当前项样式契约：
// loaded === false 时点头部展开 picker（不打开对话框）；
// loaded === true 且零工作区时点头部打开对话框；
// loaded === true 且有工作区时点头部展开 picker；
// 缺失当前工作区在头部灰化、在 picker 里用中性底 + 灰字 + ⚠。

import assert from 'node:assert/strict'
import test from 'node:test'
import { readFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { ref } from 'vue'
import { useWorkspacePicker } from './composables/useWorkspacePicker.js'

const srcRoot = path.dirname(fileURLToPath(import.meta.url))
const read = (rel) => readFile(path.join(srcRoot, rel), 'utf8')

test('头部点击行为随 loaded 与工作区数量切换', () => {
  const loaded = ref(false)
  const cloud = ref([])
  const local = ref([])
  const options = ref([])
  let openedDialog = 0

  const picker = useWorkspacePicker({
    getCloud: () => cloud.value,
    getLocal: () => local.value,
    getOptions: () => options.value,
    isLoaded: () => loaded.value,
    onOpenDialog: () => {
      openedDialog += 1
    },
  })

  assert.equal(picker.hasWorkspaces.value, true, 'loaded=false 时按有工作区处理')
  assert.equal(picker.onHeaderClick(), true)
  assert.equal(picker.state.open, true, 'loaded=false 时点头部展开 picker')
  assert.equal(openedDialog, 0, 'loaded=false 时不打开对话框')
  picker.close()

  loaded.value = true
  assert.equal(picker.hasWorkspaces.value, false, 'loaded=true 且零工作区')
  assert.equal(picker.onHeaderClick(), false)
  assert.equal(picker.state.open, false)
  assert.equal(openedDialog, 1, 'loaded=true 且零工作区时打开对话框')

  cloud.value = [{ projectId: 42, name: '', path: 'D:\\work', exists: true }]
  assert.equal(picker.hasWorkspaces.value, true)
  assert.equal(picker.onHeaderClick(), true)
  assert.equal(picker.state.open, true, 'loaded=true 且有工作区时展开 picker')
  assert.equal(openedDialog, 1)
})

test('源码断言：头部接入 loaded 与缺失态、picker 显示读取中、缺失当前项去蓝高亮', async () => {
  const header = await read('components/WorkbenchSidebarHeader.vue')
  const picker = await read('components/WorkspacePicker.vue')
  const css = await read('styles/vscode-picker.css')

  assert.match(header, /isLoaded:\s*\(\)\s*=>\s*uiOpenFolder\.loaded/)
  assert.match(header, /'is-missing':\s*currentMissing/)
  assert.match(header, /@click="picker\.onHeaderClick"/)
  assert.match(header, /:loaded="uiOpenFolder\.loaded"/)

  assert.match(picker, /v-if="!loaded && !hasAny"[\s\S]*正在读取…/)

  assert.match(
    css,
    /\.vsc-proj-btn\.is-missing[\s\S]*color:\s*var\(--vsc-tab-inactive-fg\)/,
  )
  assert.match(
    css,
    /\.vsc-pick-row\.is-current\.is-disabled[\s\S]*background:\s*var\(--vsc-row-current-bg\)/,
  )
  assert.match(
    css,
    /\.vsc-pick-row\.is-current\.is-disabled \.vsc-pick-name[\s\S]*color:\s*var\(--vsc-tab-inactive-fg\)/,
  )
})
