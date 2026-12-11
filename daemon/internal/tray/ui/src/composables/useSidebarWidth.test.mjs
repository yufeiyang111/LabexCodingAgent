// Side Bar 宽度：夹取范围与 localStorage 持久化。
//
// 拖拽过程中只改运行时宽度（每帧写 localStorage 没有意义），松手才落盘；
// 读回来的值一律过夹取，避免旧版本留下的越界值把侧栏撑到看不见编辑器。

import assert from 'node:assert/strict'
import test from 'node:test'

let seq = 0
const freshModule = () => import(`./useSidebarWidth.js?fresh=${++seq}`)

const fakeStorage = (initial = {}) => {
  const data = new Map(Object.entries(initial))
  return {
    data,
    getItem: (key) => (data.has(key) ? data.get(key) : null),
    setItem: (key, value) => data.set(key, String(value)),
    removeItem: (key) => data.delete(key),
  }
}

test('默认宽度 300，夹取范围 170~600', async () => {
  const m = await freshModule()
  assert.equal(m.SIDEBAR_WIDTH_DEFAULT, 300)
  assert.equal(m.SIDEBAR_WIDTH_MIN, 170)
  assert.equal(m.SIDEBAR_WIDTH_MAX, 600)
  assert.equal(m.clampSidebarWidth(300), 300)
  assert.equal(m.clampSidebarWidth(100), 170)
  assert.equal(m.clampSidebarWidth(900), 600)
  assert.equal(m.clampSidebarWidth(301.6), 302)
  assert.equal(m.clampSidebarWidth('abc'), 300)
  assert.equal(m.clampSidebarWidth(null), 300)
})

test('读写都走同一个 localStorage 键，越界值与异常存储都不抛错', async () => {
  const m = await freshModule()
  assert.equal(m.SIDEBAR_WIDTH_KEY, 'labex-workbench-sidebar-width')

  const storage = fakeStorage({ [m.SIDEBAR_WIDTH_KEY]: '420' })
  assert.equal(m.readSidebarWidth(storage), 420)
  m.writeSidebarWidth(storage, 1000)
  assert.equal(storage.data.get(m.SIDEBAR_WIDTH_KEY), '600')

  const broken = {
    getItem() {
      throw new Error('denied')
    },
    setItem() {
      throw new Error('denied')
    },
  }
  assert.equal(m.readSidebarWidth(broken), 300)
  assert.doesNotThrow(() => m.writeSidebarWidth(broken, 320))
})

test('apply 只改运行时宽度，commit 才落盘，重开窗口读回上次落盘的值', async () => {
  const m = await freshModule()
  const storage = fakeStorage()

  m.initSidebarWidth(storage)
  assert.equal(m.sidebarWidth.value, 300)

  m.applySidebarWidth(450)
  assert.equal(m.sidebarWidth.value, 450)
  assert.equal(storage.data.has(m.SIDEBAR_WIDTH_KEY), false, '拖拽过程中不落盘')

  m.commitSidebarWidth(storage)
  assert.equal(storage.data.get(m.SIDEBAR_WIDTH_KEY), '450')

  const reopened = await freshModule()
  reopened.initSidebarWidth(storage)
  assert.equal(reopened.sidebarWidth.value, 450)
})
