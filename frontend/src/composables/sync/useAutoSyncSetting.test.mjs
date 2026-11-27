import assert from 'node:assert/strict'
import test from 'node:test'

import { SYNC_AUTO_COPY, SYNC_TIERS } from '../../constants/sync.js'
import { useAutoSyncSetting } from './useAutoSyncSetting.js'

test('useAutoSyncSetting defaults to L1 and exposes loading state while querying server', async () => {
  let resolveGet
  const api = {
    getSettings() {
      return new Promise(resolve => { resolveGet = resolve })
    },
    async updateSettings() { return {} }
  }
  const setting = useAutoSyncSetting({ api })
  assert.equal(setting.syncTier.value, SYNC_TIERS.MANUAL)
  assert.equal(setting.enabled.value, false)
  assert.equal(setting.loading.value, false)

  const pending = setting.load(42)
  assert.equal(setting.loading.value, true)
  assert.equal(setting.busy.value, true)

  resolveGet({
    data: {
      projectId: 42,
      syncTier: 'L2',
      autoSyncEnabled: true,
      autoSyncDowngraded: false,
      consecutiveFailures: 0,
      maxConsecutiveFailures: 3,
      lastAutoSyncError: ''
    }
  })
  await pending
  assert.equal(setting.loading.value, false)
  assert.equal(setting.syncTier.value, SYNC_TIERS.AUTO)
  assert.equal(setting.enabled.value, true)
})

test('useAutoSyncSetting tracks saving state, server persistence and status downgrade projection', async () => {
  let savedTier = 'L1'
  let resolvePut
  const api = {
    async getSettings() {
      return { data: { syncTier: savedTier } }
    },
    updateSettings(_projectId, payload) {
      savedTier = payload.syncTier
      return new Promise(resolve => { resolvePut = resolve })
    }
  }
  const setting = useAutoSyncSetting({ api })
  const updating = setting.setTier(42, SYNC_TIERS.AUTO)
  assert.equal(setting.saving.value, true)
  assert.equal(setting.busy.value, true)

  resolvePut({
    data: {
      projectId: 42,
      syncTier: savedTier,
      autoSyncEnabled: true,
      autoSyncDowngraded: false,
      consecutiveFailures: 0,
      lastAutoSyncError: ''
    }
  })
  await updating
  assert.equal(setting.saving.value, false)
  assert.equal(savedTier, 'L2')
  assert.equal(setting.enabled.value, true)

  setting.syncFromStatus({
    syncTier: 'L1',
    autoSyncDowngraded: true,
    consecutiveFailures: 3,
    autoSyncMaxFailures: 3,
    autoSyncError: '自动同步连续失败 3 次，已降级为手动模式：写盘超时'
  })
  assert.equal(setting.syncTier.value, SYNC_TIERS.MANUAL)
  assert.equal(setting.enabled.value, false)
  assert.equal(setting.downgraded.value, true)
  assert.match(setting.lastAutoSyncError.value, /连续失败 3 次/)

  setting.reset()
  assert.equal(setting.syncTier.value, SYNC_TIERS.MANUAL)
  assert.equal(setting.downgraded.value, false)
  assert.equal(setting.saving.value, false)
  assert.ok(SYNC_AUTO_COPY.enabledNotice.includes('L2'))
})

test('useAutoSyncSetting keeps previous tier and records save error on failure', async () => {
  const api = {
    async getSettings() { return { data: { syncTier: 'L1' } } },
    async updateSettings() { throw new Error('网络超时') }
  }
  const setting = useAutoSyncSetting({ api })
  await assert.rejects(() => setting.setTier(42, SYNC_TIERS.AUTO), /网络超时/)
  assert.equal(setting.saving.value, false)
  assert.equal(setting.syncTier.value, SYNC_TIERS.MANUAL)
  assert.equal(setting.loadError.value, '网络超时')
})
