import test from 'node:test'
import assert from 'node:assert/strict'
import { resolveEffectiveChanges, resolveMessageChanges, resolveMessageStats } from './useEffectiveChanges.js'

test('resolveEffectiveChanges extracts additions, deletions and patches from toolCalls', () => {
  const messages = [
    {
      toolCalls: [
        {
          name: 'edit_file',
          args: { path: '/work-4425/docs/spec.md' },
          result: '@@ -1,1 +1,3 @@\n-old\n+new1\n+new2\n+new3'
        },
        {
          name: 'write_file',
          args: { path: 'work-4425/docs/tasks.md', content: 'line1\nline2\nline3' }
        }
      ],
      completionEvidence: {
        changedFiles: ['/work-4425/docs/spec.md', 'work-4425/docs/tasks.md', '/work-4425/docs/checklist.md']
      }
    }
  ]

  const changes = resolveEffectiveChanges([], messages)
  assert.equal(changes.length, 3)

  const spec = changes.find(c => c.file === 'docs/spec.md')
  assert.ok(spec)
  assert.equal(spec.additions, 3)
  assert.equal(spec.deletions, 1)
  assert.ok(spec.patch.includes('+new1'))

  const tasks = changes.find(c => c.file === 'docs/tasks.md')
  assert.ok(tasks)
  assert.equal(tasks.additions, 3)
  assert.equal(tasks.deletions, 0)
  assert.equal(tasks.status, 'added')

  const checklist = changes.find(c => c.file === 'docs/checklist.md')
  assert.ok(checklist)
  assert.equal(checklist.additions, 0)
  assert.equal(checklist.deletions, 0)
})

test('resolveEffectiveChanges prioritizes active sessionChanges', () => {
  const sessionChanges = [
    { file: 'docs/spec.md', patch: '@@ -1,1 +1,2 @@\n-a\n+b\n+c', additions: 2, deletions: 1 }
  ]
  const changes = resolveEffectiveChanges(sessionChanges, [])
  assert.equal(changes.length, 1)
  assert.equal(changes[0].file, 'docs/spec.md')
  assert.equal(changes[0].additions, 2)
  assert.equal(changes[0].deletions, 1)
})

test('resolveMessageChanges and resolveMessageStats compute per-message turn statistics accurately', () => {
  const msg1 = {
    role: 'assistant',
    toolCalls: [
      {
        name: 'edit_file',
        args: { path: 'src/main.js' },
        result: '@@ -1,2 +1,4 @@\n-a\n-b\n+c\n+d\n+e\n+f'
      }
    ]
  }
  const msg2 = {
    role: 'assistant',
    toolCalls: [
      {
        name: 'write_file',
        args: { path: 'src/config.json', content: '{\n  "version": 1\n}' }
      }
    ]
  }

  const changes1 = resolveMessageChanges(msg1)
  assert.equal(changes1.length, 1)
  assert.equal(changes1[0].file, 'src/main.js')
  assert.equal(changes1[0].additions, 4)
  assert.equal(changes1[0].deletions, 2)

  const stats1 = resolveMessageStats(msg1)
  assert.equal(stats1.additions, 4)
  assert.equal(stats1.deletions, 2)
  assert.equal(stats1.count, 1)

  const changes2 = resolveMessageChanges(msg2)
  assert.equal(changes2.length, 1)
  assert.equal(changes2[0].file, 'src/config.json')
  assert.equal(changes2[0].additions, 3)
  assert.equal(changes2[0].deletions, 0)
})

// ===== 每消息缓存（模板里同一条消息一次渲染要算 4 次）=====

function makeCachedMessage(overrides = {}) {
  return {
    role: 'assistant',
    content: 'x',
    fileChanges: [{ file: 'src/a.js', patch: '+a\n-a\n x' }],
    toolCalls: [],
    _nextOrder: 0,
    ...overrides
  }
}

test('同一条消息多次调用返回同一个数组实例（缓存命中）', () => {
  const msg = makeCachedMessage()
  const first = resolveMessageChanges(msg)
  const second = resolveMessageChanges(msg)
  assert.equal(first, second, '应返回同一引用，避免重复扫描 patch')
  assert.equal(msg._changesCache, first)
})

test('resolveMessageStats 复用同一份缓存，不重复扫描', () => {
  const msg = makeCachedMessage()
  const changes = resolveMessageChanges(msg)
  const stats = resolveMessageStats(msg)
  assert.equal(msg._changesCache, changes)
  assert.equal(stats.count, changes.length)
})

test('_nextOrder 递增后缓存失效并重新计算', () => {
  const msg = makeCachedMessage()
  const first = resolveMessageChanges(msg)
  msg._nextOrder += 1
  const second = resolveMessageChanges(msg)
  assert.notEqual(first, second, '内容变化后应重算')
  assert.equal(second.length, first.length, '本条用例只加了序号，结果数量应一致')
})

test('toolCalls 数量变化后缓存失效', () => {
  const msg = makeCachedMessage()
  const first = resolveMessageChanges(msg)
  msg.toolCalls.push({ name: 'edit_file', args: { path: 'src/b.js', old_string: 'a', new_string: 'b' } })
  const second = resolveMessageChanges(msg)
  assert.notEqual(first, second)
  assert.ok(second.some(c => c.file === 'src/b.js'), '新增工具调用产生的改动应被纳入')
})

test('fileChanges 数量变化后缓存失效', () => {
  const msg = makeCachedMessage()
  const first = resolveMessageChanges(msg)
  msg.fileChanges.push({ file: 'src/c.js', patch: '+x\n-y' })
  const second = resolveMessageChanges(msg)
  assert.notEqual(first, second)
  assert.equal(second.length, 2)
})

test('completionEvidence 出现后缓存失效', () => {
  const msg = makeCachedMessage({ fileChanges: [] })
  const first = resolveMessageChanges(msg)
  assert.equal(first.length, 0)
  msg.completionEvidence = { changedFiles: ['src/d.js'] }
  const second = resolveMessageChanges(msg)
  assert.notEqual(first, second)
  assert.ok(second.some(c => c.file === 'src/d.js'))
})

test('不同消息各自独立缓存，互不干扰', () => {
  const a = makeCachedMessage({ fileChanges: [{ file: 'src/a.js', patch: '+1' }] })
  const b = makeCachedMessage({ fileChanges: [{ file: 'src/b.js', patch: '+2' }] })
  const ca = resolveMessageChanges(a)
  const cb = resolveMessageChanges(b)
  assert.equal(ca[0].file, 'src/a.js')
  assert.equal(cb[0].file, 'src/b.js')
  assert.notEqual(ca, cb)
})

test('空消息返回空数组且不抛错', () => {
  assert.deepEqual(resolveMessageChanges(null), [])
  assert.deepEqual(resolveMessageChanges(undefined), [])
  assert.deepEqual(resolveMessageStats(null), { additions: 0, deletions: 0, count: 0 })
})

test('缓存不影响改动统计数值', () => {
  const msg = makeCachedMessage()
  const first = resolveMessageStats(msg)
  const second = resolveMessageStats(msg)
  assert.deepEqual(first, second)
})

test('resolveEffectiveChanges 本身仍然无缓存，每次返回新数组', () => {
  const sessionChanges = [{ file: 'src/s.js', patch: '+a' }]
  const messages = [makeCachedMessage()]
  const one = resolveEffectiveChanges(sessionChanges, messages)
  const two = resolveEffectiveChanges(sessionChanges, messages)
  assert.notEqual(one, two, '全量合并每次都应返回新数组')
  assert.equal(one.length, 2)
})
