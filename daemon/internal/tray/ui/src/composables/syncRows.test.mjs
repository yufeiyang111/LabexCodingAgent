// 同步行派生的契约测试。
//
// 迁移自原 app_status.test.mjs：「recentSyncs 缺失或未知 state 绝不误报完成」
// 与「activeSyncs 阶段如实渲染」。这两条是正确性约束，不是实现细节。

import assert from 'node:assert/strict'
import test from 'node:test'
import { activeSyncRows, recentSyncRows } from './syncRows.js'

const rowText = (row) => `${row.title} | ${row.detail} | ${row.tag}`

test('已知终态才给结论：completed / failed / timed_out', () => {
  const rows = recentSyncRows([
    { workspaceId: '10', state: 'completed', files: 4, appliedFiles: 4, cursor: 20, totalMs: 120, recordedAt: '2026-12-08T08:00:00Z' },
    { workspaceId: '11', state: 'failed', errorKind: 'apply', error: 'disk full', files: 2, appliedFiles: 0, recordedAt: '2026-12-08T07:59:00Z' },
    { workspaceId: '12', state: 'timed_out', errorKind: 'timeout', error: '响应超时', recordedAt: '2026-12-08T07:58:00Z' },
  ])

  assert.equal(rows.length, 3)
  assert.match(rowText(rows[0]), /完成/)
  assert.match(rowText(rows[1]), /失败.*disk full/)
  assert.match(rowText(rows[2]), /超时/)
})

test('缺失或未知 state 绝不误报完成，并如实展示已有错误', () => {
  const rows = recentSyncRows([
    { workspaceId: '10', state: 'completed', files: 1, appliedFiles: 1, recordedAt: '2026-12-08T08:01:00Z' },
    { workspaceId: '13', files: 2, appliedFiles: 2, cursor: 9, recordedAt: '2026-12-08T07:57:00Z' },
    { workspaceId: '14', state: 'partial_pending', files: 3, appliedFiles: 1, recordedAt: '2026-12-08T07:56:00Z' },
    { workspaceId: '15', state: 'weird_state', errorKind: 'transport', error: 'broken pipe', recordedAt: '2026-12-08T07:55:00Z' },
    { workspaceId: '16', error: 'write failed', recordedAt: '2026-12-08T07:54:00Z' },
  ])

  assert.equal(rows.length, 5)
  assert.match(rowText(rows[0]), /完成/)

  assert.equal(rowText(rows[1]).includes('完成'), false)
  assert.match(rowText(rows[1]), /状态未标注/)

  assert.equal(rowText(rows[2]).includes('完成'), false)
  assert.match(rowText(rows[2]), /状态未知/)

  assert.equal(rowText(rows[3]).includes('完成'), false)
  assert.match(rowText(rows[3]), /状态未知.*broken pipe/)

  assert.equal(rowText(rows[4]).includes('完成'), false)
  assert.match(rowText(rows[4]), /状态未标注.*write failed/)
})

test('recentSyncs 缺失或非数组时返回空列表，不伪造任何行', () => {
  assert.deepEqual(recentSyncRows(undefined), [])
  assert.deepEqual(recentSyncRows(null), [])
  assert.deepEqual(recentSyncRows('nope'), [])
})

test('活跃同步如实渲染阶段、来源、分页与错误', () => {
  const rows = activeSyncRows([
    { operationId: 3, workspaceId: '42', phase: 'pull_sent', page: 1, files: 0, appliedFiles: 0, cursor: 7 },
    { operationId: 4, workspaceId: '73', phase: 'applying', page: 2, hasMore: true, files: 5, appliedFiles: 3, cursor: 11 },
    { operationId: 5, workspaceId: '99', phase: 'timed_out', errorKind: 'timeout', error: '同步响应超时' },
  ])

  assert.equal(rows.length, 3)
  assert.match(rowText(rows[0]), /等待云端/)
  assert.match(rowText(rows[0]), /project 42/)
  assert.match(rowText(rows[1]), /写盘应用/)
  assert.match(rowText(rows[1]), /第 2 页（仍有续页）/)
  assert.match(rowText(rows[1]), /包内 5 \/ 写盘 3 文件/)
  assert.match(rowText(rows[2]), /响应超时/)
  assert.match(rowText(rows[2]), /同步响应超时/)
})

test('活跃同步的未知阶段不落到「完成」，直接展示原始阶段名', () => {
  const rows = activeSyncRows([{ operationId: 9, workspaceId: '42', phase: 'mystery_phase' }])
  assert.equal(rows.length, 1)
  assert.match(rowText(rows[0]), /mystery_phase/)
  assert.equal(rowText(rows[0]).includes('完成'), false)
})

test('activeSyncs 缺失或非数组时返回空列表', () => {
  assert.deepEqual(activeSyncRows(undefined), [])
  assert.deepEqual(activeSyncRows(null), [])
  assert.deepEqual(activeSyncRows(42), [])
})
