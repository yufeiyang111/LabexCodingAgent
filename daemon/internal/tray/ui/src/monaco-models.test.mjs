// Monaco model 生命周期契约：每个标签一个 model，切标签走 setModel。
//
// 读源码断言：node --test 不带 DOM，.vue 也无法直接 import。
// 这条契约对应一个真实 bug：早期实现全局只有一个 model，切标签用 editor.setValue，
// 撤销栈被清空、光标位置跨文件串。

import assert from 'node:assert/strict'
import test from 'node:test'
import { readFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const srcRoot = path.dirname(fileURLToPath(import.meta.url))
const read = (rel) => readFile(path.join(srcRoot, rel), 'utf8')

test('MonacoHost 与 model 层用 createModel / setModel / model.dispose()', async () => {
  const host = await read('components/MonacoHost.vue')
  const models = await read('composables/useMonacoModels.js')

  assert.match(models, /monaco\.editor\.createModel\(content, language\)/, '必须按标签创建 model')
  assert.match(models, /model\.dispose\(\)/, '关闭标签必须 dispose model')
  assert.match(host, /editor\.setModel\(/, '切标签必须走 setModel')
  assert.match(host, /useMonacoModels/)
  assert.match(host, /modelFor\(/)
})

test('切标签与外部内容替换都不走 editor.setValue', async () => {
  const host = await read('components/MonacoHost.vue')
  const models = await read('composables/useMonacoModels.js')

  for (const [name, text] of [
    ['MonacoHost.vue', host],
    ['useMonacoModels.js', models],
  ]) {
    assert.equal(
      /editor\.setValue\(/.test(text),
      false,
      `${name} 不得用 editor.setValue（会清空撤销栈）`,
    )
  }

  // 外部内容替换用 model.setValue，且只在内容真的变了时。
  assert.match(models, /model\.setValue\(content\)/)
  assert.match(models, /model\.getValue\(\) === content/)
})

test('切标签时保存并还原 view state，光标与滚动位置跟着标签走', async () => {
  const host = await read('components/MonacoHost.vue')
  const models = await read('composables/useMonacoModels.js')

  assert.match(models, /editor\.saveViewState\(\)/)
  assert.match(models, /editor\.restoreViewState\(state\)/)
  assert.match(host, /saveViewState\(currentTabId, editor\)/)
  assert.match(host, /restoreViewState\(tabId, editor\)/)
})

test('关闭标签与卸载时释放 model，不泄漏', async () => {
  const host = await read('components/MonacoHost.vue')
  const models = await read('composables/useMonacoModels.js')

  assert.match(host, /openTabIds/, 'MonacoHost 必须知道哪些标签还开着')
  assert.match(models, /const disposeExcept = \(openTabIds\)/)
  assert.match(models, /const disposeAll = \(\)/)
  assert.match(models, /models\.clear\(\)/)
  assert.match(host, /disposeAll\(\)/, '卸载时必须释放全部 model')
})

test('语言切换用 setModelLanguage，不重建 model', async () => {
  const models = await read('composables/useMonacoModels.js')
  const syncLanguage = models.slice(
    models.indexOf('const syncLanguage'),
    models.indexOf('const saveViewState'),
  )
  assert.match(syncLanguage, /monaco\.editor\.setModelLanguage\(model, language\)/)
  assert.equal(/createModel/.test(syncLanguage), false, '切语言不得重建 model')
})

test('切标签后显式同步光标，避免状态栏停在上一个标签上', async () => {
  const host = await read('components/MonacoHost.vue')
  const watcher = host.slice(host.indexOf('() => props.tabId'), host.indexOf('// 外部内容变化'))
  assert.match(watcher, /editor\.getPosition\(\)/)
  assert.match(watcher, /emit\('cursor', position\.lineNumber, position\.column\)/)
})
