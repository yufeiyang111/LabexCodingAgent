import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import test from 'node:test'

import { SYNC_AUTO_COPY, SYNC_TIERS } from '../../constants/sync.js'

const TOGGLE_URL = new URL('./SyncAutoTierToggle.vue', import.meta.url)
const PANEL_URL = new URL('./SyncPanel.vue', import.meta.url)
const WORKSPACE_URL = new URL('../../views/CloudWorkspace.vue', import.meta.url)

test('SyncAutoTierToggle renders loading, save error, current tier and downgrade reason from constants', async () => {
  const source = await readFile(TOGGLE_URL, 'utf8')
  assert.match(source, /SYNC_AUTO_COPY/)
  assert.match(source, /SYNC_TIERS/)
  assert.match(source, /role="switch"/)
  assert.match(source, /props\.saving/)
  assert.match(source, /props\.loading/)
  assert.match(source, /downgradeReason/)
  assert.match(source, /SYNC_AUTO_COPY\.saveErrorPrefix/)
  assert.match(source, /var\(--theme-/)
  assert.equal(/#[0-9a-fA-F]{3,8}\b/.test(source), false, '不得写死 hex 颜色值')
  assert.ok(SYNC_AUTO_COPY.loadingLabel && SYNC_AUTO_COPY.saveErrorPrefix)
})

test('SyncPanel and CloudWorkspace wire L1/L2 auto-sync switch, error display and server refresh', async () => {
  const [panel, workspace] = await Promise.all([
    readFile(PANEL_URL, 'utf8'),
    readFile(WORKSPACE_URL, 'utf8')
  ])

  assert.match(panel, /<SyncAutoTierToggle/)
  assert.match(panel, /@toggle="emit\('toggle-auto-sync', \$event\)"/)
  assert.match(panel, /:saving="autoSyncSaving"/)
  assert.match(panel, /:error="autoSyncError"/)
  assert.match(panel, /:downgrade-reason="autoSyncDowngradeReason"/)

  assert.match(workspace, /useAutoSyncSetting/)
  assert.match(workspace, /:sync-tier="autoSyncSetting\.syncTier\.value"/)
  assert.match(workspace, /:auto-sync-saving="autoSyncSetting\.saving\.value"/)
  assert.match(workspace, /:auto-sync-error="autoSyncSetting\.loadError\.value"/)
  assert.match(workspace, /@toggle-auto-sync="handleToggleAutoSync"/)
  assert.match(workspace, /autoSyncSetting\.setTier\(projectId\.value, targetTier\)[\s\S]*autoSyncSetting\.load\(projectId\.value\)[\s\S]*daemonSync\.refreshStatus\(projectId\.value\)/)
  assert.ok(SYNC_TIERS.MANUAL === 'L1' && SYNC_TIERS.AUTO === 'L2')
})
