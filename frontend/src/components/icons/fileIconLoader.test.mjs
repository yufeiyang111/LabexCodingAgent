import assert from 'node:assert/strict'
import test from 'node:test'
import { readFile } from 'node:fs/promises'

const loader = await readFile(new URL('./fileIconLoader.js', import.meta.url), 'utf8')
const fileIcon = await readFile(new URL('./FileIcon.vue', import.meta.url), 'utf8')
const fileIcons = await readFile(new URL('./fileIcons.js', import.meta.url), 'utf8')

test('icon table is loaded through a dynamic import, not the static graph', () => {
  // 54 个内联 SVG 约 44 KB gzip；静态 import 会让工作区外壳等它下载完才能挂载
  assert.match(loader, /import\('\.\/fileIcons\.js'\)/)
  assert.doesNotMatch(loader, /^import .* from '\.\/fileIcons\.js'/m)
  assert.doesNotMatch(fileIcon, /from '\.\/fileIcons'/)
})

test('concurrent callers share one request and failure stays retryable', () => {
  assert.match(loader, /if \(!pending\)/)
  assert.match(loader, /pending = null/)
  // 成功结果缓存在 ref 上，后续挂载不再发请求
  assert.match(loader, /if \(fileIconForRef\.value\) return Promise\.resolve/)
})

test('icon box reserves its final size before the table arrives', () => {
  // 图标是后到的；不预留尺寸会让每一行在图标到达时向右跳 14px
  assert.match(fileIcon, /placeholderStyle/)
  assert.match(fileIcon, /width: edge, height: edge/)
  // 文件夹图标是内联 Feather path，不依赖图标表，必须立即渲染
  assert.match(fileIcon, /v-if="kind === 'folder'"/)
})

test('icon table still covers the extensions the tree relies on', () => {
  // 懒加载只改变加载时机，映射表本身不能缩水
  for (const ext of ['vue', 'ts', 'py', 'java', 'go', 'rs', 'md', 'json', 'yml', 'sql', 'sh']) {
    assert.match(fileIcons, new RegExp(`\\b${ext}: `), `缺少扩展名 ${ext}`)
  }
  assert.match(fileIcons, /'dockerfile': IconDocker/)
  assert.match(fileIcons, /export function fileIconFor/)
})
