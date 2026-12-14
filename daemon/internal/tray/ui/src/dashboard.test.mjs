// 看板的补充数据：上次同步时间、累计成功率、平均耗时、运行概况。
//
// 这些全部从已有的 /api/status 与 /api/stats 派生，不新增接口：
// 看板原本只回答「绑了几个目录 / 待处理几条 / 上次同步几个文件 / 连没连上」，
// 剩下三个最常被问的问题（什么时候同步的、成功率多少、数据在哪）没有答案。

import assert from 'node:assert/strict'
import test from 'node:test'
import { readFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

import { formatClock, formatDuration, relativeFromISO } from './composables/labels.js'

const srcRoot = path.dirname(fileURLToPath(import.meta.url))
const read = (rel) => readFile(path.join(srcRoot, rel), 'utf8')

test('formatDuration 分档：毫秒 / 秒 / 分秒', () => {
  assert.equal(formatDuration(0), '—')
  assert.equal(formatDuration(-5), '—')
  assert.equal(formatDuration('abc'), '—')
  assert.equal(formatDuration(240), '240 ms')
  assert.equal(formatDuration(1500), '1.5 秒')
  assert.equal(formatDuration(59_000), '59.0 秒')
  assert.equal(formatDuration(75_000), '1 分 15 秒')
})

test('formatClock 只给时分，非法值返回空串', () => {
  assert.equal(formatClock(''), '')
  assert.equal(formatClock('not-a-date'), '')
  const iso = new Date(2026, 11, 13, 9, 5, 30).toISOString()
  assert.equal(formatClock(iso), '09:05')
})

test('relativeFromISO 把 ISO 串转成相对时间，空值与非法值返回空串', () => {
  assert.equal(relativeFromISO(''), '')
  assert.equal(relativeFromISO('nope'), '')
  const justNow = new Date(Date.now() - 20_000).toISOString()
  assert.equal(relativeFromISO(justNow), '刚刚')
  const twoHours = new Date(Date.now() - 2 * 3600 * 1000).toISOString()
  assert.equal(relativeFromISO(twoHours), '2 小时前')
})

test('看板卡片扩到七张，每张都有图标与语气', async () => {
  const view = await read('views/DashboardView.vue')

  // 新增的四张：上次同步、累计成功率、平均耗时；卡片总数从 4 变 7。
  for (const label of ['上次同步', '累计成功率', '平均同步耗时', '已绑定目录', '待处理变更', '连接状态']) {
    assert.ok(view.includes(label), `看板必须有「${label}」卡片`)
  }
  assert.match(view, /icon: 'sync'/)
  assert.match(view, /icon: 'chart'/)
  assert.match(view, /icon: 'gauge'/)
  // 语气只改颜色，不改排版。
  assert.match(view, /tone: pendingCount\.value > 0 \? 'warn' : 'normal'/)
  assert.match(view, /tone: successRate\.value !== null && successRate\.value < 80 \? 'warn' : 'normal'/)

  // 成功率与平均耗时来自已有的 /api/stats，不新增接口。
  assert.match(view, /uiState\.stats/)
  assert.match(view, /st\.succeeded \/ st\.total/)
  assert.match(view, /st\.avgTotalMs/)
  assert.equal(/fetch\(/.test(view), false, '看板不得自己发请求（refreshStats 在 useDesktopState）')
})

test('运行概况四项：平台 / 同步能力 / 数据目录 / 凭据位置', async () => {
  const view = await read('views/DashboardView.vue')
  for (const label of ['平台', '同步能力', '数据目录', '凭据位置']) {
    assert.ok(view.includes(`label: '${label}'`), `运行概况必须有「${label}」`)
  }
  assert.match(view, /class="runtime-list"/)
  assert.match(view, /class="runtime-row"/)
  assert.match(view, /<AppIcon :name="row\.icon" \/>/)
})

test('StatCard 支持图标与语气，缺图标时不画空方块', async () => {
  const card = await read('components/StatCard.vue')
  assert.match(card, /icon: \{ type: String, default: '' \}/)
  assert.match(card, /tone: \{ type: String, default: 'normal' \}/)
  assert.match(card, /<AppIcon v-if="icon" :name="icon" \/>/)
  assert.match(card, /:class="toneClass"/)
})

test('语气色只在 theme.css 里定义，且不改字号字重', async () => {
  const css = await read('styles/theme.css')
  const warn = /\.stat-value\.is-warn\s*\{([^}]*)\}/.exec(css)
  const danger = /\.stat-value\.is-danger\s*\{([^}]*)\}/.exec(css)
  assert.ok(warn, '必须定义 .stat-value.is-warn')
  assert.ok(danger, '必须定义 .stat-value.is-danger')
  assert.match(warn[1], /color:/)
  assert.match(danger[1], /color:/)
  assert.equal(/font-size|font-weight/.test(warn[1] + danger[1]), false, '语气只改颜色')
})
