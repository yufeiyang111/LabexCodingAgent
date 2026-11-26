// 生成 shared/sync-verdict-vectors.json。
//
// 期望值必须来自**真实 JS 实现**，不是人手抄表格。理由：这张判定表有 22 条分支，
// 其中 3 条（delete+before=null、createdInBatch、afterTruncated 优先级）光读代码
// 就会读错——生成器保证向量固化的是实现行为，不是阅读印象。
//
// 用法：node scripts/acceptance/generate-verdict-vectors.mjs
//   --check  只校验现有向量文件与实现一致，不写入（供 CI 用）
import { writeFileSync, readFileSync, existsSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { dirname, resolve } from 'node:path'

import { classifyFile } from '../../src/composables/sync/syncFileVerdict.js'

const here = dirname(fileURLToPath(import.meta.url))
const repoRoot = resolve(here, '../..')
const target = resolve(repoRoot, '../shared/sync-verdict-vectors.json')

const FILE_DEFAULTS = {
  changeId: '00000000-0000-0000-0000-000000000001',
  changeSetId: 1,
  path: 'src/app.js',
  changeType: 'modify',
  status: 'pending',
  beforeExisted: true,
  beforeContent: 'A',
  afterContent: 'B',
  beforeTruncated: false,
  afterTruncated: false
}

const LOCAL_DEFAULTS = {
  exists: true,
  content: 'A',
  unknown: false,
  createdInBatch: false,
  delivered: true
}

/** 每条向量只写与默认值不同的字段，避免文件被样板字段淹没。 */
const CASES = [
  // ---- delete 分支（4 条） ----
  {
    name: 'delete-already-absent',
    desc: '删除但本地已不存在：本地与云端一致，无需动作',
    file: { changeType: 'delete', afterContent: null },
    local: { exists: false, content: null }
  },
  {
    name: 'delete-truncated-baseline',
    desc: '删除且基线被截断：无法确认本地就是被删的那份',
    file: { changeType: 'delete', afterContent: null, beforeTruncated: true },
    local: {}
  },
  {
    name: 'delete-content-drift',
    desc: '删除但本地内容已变：用户改过，不能删',
    file: { changeType: 'delete', afterContent: null },
    local: { content: 'C' }
  },
  {
    name: 'delete-null-baseline-with-local-content',
    desc: '删除且基线为 null：无法比对，按删除执行（实现如此，不额外拦）',
    file: { changeType: 'delete', beforeContent: null, afterContent: null },
    local: { content: 'C' }
  },
  {
    name: 'delete-after-truncated-ignored',
    desc: '删除时 afterTruncated 无意义：删除不写内容，截断不构成阻碍',
    file: { changeType: 'delete', afterContent: null, afterTruncated: true },
    local: {}
  },
  {
    name: 'delete-null-baseline-missing-local',
    desc: '删除且基线为 null 且本地不存在：走 already-absent（不是可删步骤）。与 delete-null-baseline-with-local-content 配对，用来区分 delete 分支是否真的执行',
    file: { changeType: 'delete', beforeContent: null, afterContent: null },
    local: { exists: false, content: null }
  },

  // ---- create 分支（5 条） ----
  {
    name: 'create-absent',
    desc: '新建且本地不存在：正常写入',
    file: { changeType: 'create', beforeExisted: false, beforeContent: null },
    local: { exists: false, content: null }
  },
  {
    name: 'create-already-applied',
    desc: '新建但本地已是目标内容：重叠窗口重复投递，跳过',
    file: { changeType: 'create', beforeExisted: false, beforeContent: null },
    local: { content: 'B' }
  },
  {
    name: 'create-local-occupied',
    desc: '新建但本地已有同名不同内容文件：用户文件，不能覆盖',
    file: { changeType: 'create', beforeExisted: false, beforeContent: null },
    local: { content: 'Z' }
  },
  {
    name: 'create-in-batch-modified',
    desc: '本批次刚创建的文件被再次修改：继续写，不算占用',
    file: { changeType: 'create', beforeExisted: false, beforeContent: null },
    local: { content: 'Z', createdInBatch: true }
  },
  {
    name: 'create-in-batch-already-target',
    desc: '本批次刚创建且内容已是目标：跳过',
    file: { changeType: 'create', beforeExisted: false, beforeContent: null },
    local: { content: 'B', createdInBatch: true }
  },
  {
    name: 'modify-with-before-existed-false',
    desc: 'changeType=modify 但 beforeExisted=false：按新建处理（不是修改）',
    file: { changeType: 'modify', beforeExisted: false, beforeContent: null },
    local: { content: 'Z' }
  },

  // ---- modify 分支（7 条） ----
  {
    name: 'modify-missing-local-delivered',
    desc: '修改但本地被删且曾交付过：用户删的，不能悄悄复活',
    file: {},
    local: { exists: false, content: null }
  },
  {
    name: 'modify-missing-local-never-delivered',
    desc: '修改且本地不存在但从未交付：首次同步到空目录，正常写',
    file: {},
    local: { exists: false, content: null, delivered: false }
  },
  {
    name: 'modify-already-applied',
    desc: '修改但本地已是目标内容：跳过（先比目标态再比基线）',
    file: {},
    local: { content: 'B' }
  },
  {
    name: 'modify-truncated-baseline',
    desc: '修改且基线被截断：不能把截断内容当基线',
    file: { beforeTruncated: true },
    local: {}
  },
  {
    name: 'modify-null-baseline',
    desc: '修改且基线为 null：无从比对，按可写处理',
    file: { beforeContent: null },
    local: { content: 'Z' }
  },
  {
    name: 'modify-clean',
    desc: '修改且本地等于基线：正常写入',
    file: {},
    local: {}
  },
  {
    name: 'modify-content-drift',
    desc: '修改且本地既非基线也非目标：用户改过，冲突',
    file: {},
    local: { content: 'C' }
  },

  // ---- 截断目标（2 条，优先级高于 create/modify 分支） ----
  {
    name: 'modify-after-truncated',
    desc: '目标内容被截断：写下去就是残缺文件',
    file: { afterTruncated: true },
    local: {}
  },
  {
    name: 'create-after-truncated',
    desc: '新建但目标内容被截断：同样不允许写',
    file: { changeType: 'create', beforeExisted: false, beforeContent: null, afterTruncated: true },
    local: { exists: false, content: null }
  },

  // ---- 探针未知（2 条，优先级最高） ----
  {
    name: 'probe-unknown-modify',
    desc: '本地不可读：任何策略都不得绕过',
    file: {},
    local: { unknown: true }
  },
  {
    name: 'probe-unknown-delete',
    desc: '本地不可读 + 删除：未知优先于删除分支',
    file: { changeType: 'delete', afterContent: null },
    local: { unknown: true }
  },
  {
    name: 'local-exists-null-not-unknown',
    desc: 'exists=null 在判定层不等于未知：归一层（local view）负责把 exists=null 转成 unknown=true，漏转就会得到 missing-local。Go 侧必须在视图层归一，不能在判定层补',
    file: {},
    local: { exists: null, content: null }
  }
]

const vectors = CASES.map(item => {
  const file = { ...FILE_DEFAULTS, ...item.file }
  const local = { ...LOCAL_DEFAULTS, ...item.local }
  const verdict = classifyFile(file, local)
  return {
    name: item.name,
    desc: item.desc,
    file: diff(FILE_DEFAULTS, file),
    local: diff(LOCAL_DEFAULTS, local),
    expect: verdict.kind === 'step'
      ? { kind: 'step', op: verdict.op }
      : { kind: verdict.kind, reason: verdict.reason }
  }
})

/** 只保留与默认值不同的键；默认值由文件头的 defaults 承载。 */
function diff(defaults, value) {
  const out = {}
  for (const [key, v] of Object.entries(value)) {
    if (defaults[key] !== v) out[key] = v
  }
  return out
}

const payload = {
  $comment: '双端共享的冲突判定向量。改这里必须两端同时跑通；生成器见 frontend/scripts/acceptance/generate-verdict-vectors.mjs',
  version: 1,
  defaults: { file: FILE_DEFAULTS, local: LOCAL_DEFAULTS },
  vectors
}

const text = `${JSON.stringify(payload, null, 2)}\n`

if (process.argv.includes('--check')) {
  if (!existsSync(target)) {
    console.error(`向量文件不存在：${target}`)
    process.exit(1)
  }
  // Windows 默认 core.autocrlf=true 会把 JSON 检出为 CRLF；比对前需与 SyncTransportVectorsTest 一致归一换行符。
  const current = readFileSync(target, 'utf8').replace(/\r\n/g, '\n')
  if (current !== text) {
    console.error('向量文件与 JS 实现不一致。请运行 node scripts/acceptance/generate-verdict-vectors.mjs 重新生成，并确认 Go 侧同时更新。')
    process.exit(1)
  }
  console.log(`向量文件与实现一致：${vectors.length} 条`)
} else {
  writeFileSync(target, text, 'utf8')
  console.log(`已写入 ${vectors.length} 条向量：${target}`)
}
