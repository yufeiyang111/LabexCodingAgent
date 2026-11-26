// 共享冲突判定向量的 JS 侧测试。
//
// 这个文件的价值不在"断言 classifyFile 能跑"，而在**把跨端契约钉住**：
// Go 侧读同一份 JSON、跑同一个断言表。任何一侧改了判定顺序或漏了分支，
// 两边的 CI 都会红。向量本身由生成器从真实实现产出（见 generate-verdict-vectors.mjs）。
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { dirname, resolve } from 'node:path'

import { classifyFile } from './syncFileVerdict.js'

const here = dirname(fileURLToPath(import.meta.url))
const vectorsPath = resolve(here, '../../../../shared/sync-verdict-vectors.json')
const payload = JSON.parse(readFileSync(vectorsPath, 'utf8'))

const { defaults, vectors } = payload

// 向量里的 reason 是字符串；kind=step 时用 op 区分 write/delete。
function actualOf(vector) {
  const file = { ...defaults.file, ...vector.file }
  const local = { ...defaults.local, ...vector.local }
  const result = classifyFile(file, local)
  return result.kind === 'step'
    ? { kind: 'step', op: result.op }
    : { kind: result.kind, reason: result.reason }
}

test('向量文件结构完整', () => {
  assert.ok(Array.isArray(vectors), 'vectors 必须是数组')
  assert.ok(vectors.length >= 20, `向量数量偏少：${vectors.length}，覆盖不足`)
  const names = new Set()
  for (const vector of vectors) {
    assert.ok(vector.name, '每条向量必须有 name')
    assert.ok(!names.has(vector.name), `向量名重复：${vector.name}`)
    names.add(vector.name)
    assert.ok(vector.expect, `${vector.name} 缺少 expect`)
    assert.ok(['skip', 'conflict', 'step'].includes(vector.expect.kind), `${vector.name} kind 非法`)
  }
})

test('六类冲突原因全部被覆盖', () => {
  const reasons = new Set(
    vectors.filter(v => v.expect.kind === 'conflict').map(v => v.expect.reason)
  )
  const required = [
    'missing-local', 'content-drift', 'local-occupied',
    'truncated-baseline', 'truncated-target', 'probe-unknown'
  ]
  for (const reason of required) {
    assert.ok(reasons.has(reason), `缺少冲突原因向量：${reason}`)
  }
})

for (const vector of vectors) {
  test(`向量：${vector.name}`, () => {
    assert.deepEqual(
      actualOf(vector),
      vector.expect,
      `${vector.desc ?? ''}\nfile=${JSON.stringify(vector.file)}\nlocal=${JSON.stringify(vector.local)}`
    )
  })
}
