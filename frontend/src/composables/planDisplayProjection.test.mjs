import assert from 'node:assert/strict'
import test from 'node:test'

import { projectPlanItems } from './planDisplayProjection.js'

test('structured plan rows drive status from the normalized status field', () => {
  const items = projectPlanItems(null, JSON.stringify([
    { index: 1, title: '识别项目结构、语言与关键入口', status: 'completed', completed: true, current: false },
    { index: 2, title: '复核高风险发现', status: 'in_progress', completed: false, current: true },
    { index: 3, title: '汇总按严重程度排序的问题', status: 'pending', completed: false, current: false }
  ]))

  assert.deepEqual(items.map(item => [item.text, item.status]), [
    ['识别项目结构、语言与关键入口', 'completed'],
    ['复核高风险发现', 'current'],
    ['汇总按严重程度排序的问题', 'pending']
  ])
})

test('legacy rows whose title still carries a broken status fragment are repaired', () => {
  const items = projectPlanItems(null, JSON.stringify([
    { title: 'completed] 识别项目结构', status: 'completed' },
    { title: 'done] 扫描空指针', status: 'completed' },
    { title: 'in progress] 复核高风险发现', status: 'pending' },
    { title: 'completed] 汇总问题', status: 'pending' }
  ]))

  assert.deepEqual(items.map(item => [item.text, item.status]), [
    ['识别项目结构', 'completed'],
    ['扫描空指针', 'completed'],
    ['复核高风险发现', 'current'],
    ['汇总问题', 'completed']
  ])
})

test('plain text plans parse bracket, emoji and word markers without eating title characters', () => {
  const items = projectPlanItems([
    '## 阶段一',
    '- [completed] 2FA login flow',
    '- [in progress] 复核高风险发现',
    '- [ ] 汇总问题',
    '- ✅ Ship it',
    '- 🔄 Still in flight',
    '- [x] Classic checkbox'
  ], null)

  assert.equal(items[0].isHeader, true)
  assert.deepEqual(items.slice(1).map(item => [item.text, item.status]), [
    ['2FA login flow', 'completed'],
    ['复核高风险发现', 'current'],
    ['汇总问题', 'pending'],
    ['Ship it', 'completed'],
    ['Still in flight', 'current'],
    ['Classic checkbox', 'completed']
  ])
})

test('a string plan is split into lines the same way', () => {
  const items = projectPlanItems('- [done] A\n- [pending] B', undefined)

  assert.deepEqual(items.map(item => [item.text, item.status]), [['A', 'completed'], ['B', 'pending']])
})

test('no plan yields no items', () => {
  assert.deepEqual(projectPlanItems('', ''), [])
  assert.deepEqual(projectPlanItems(null, null), [])
})
