import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import test from 'node:test'

import { isNoConfirmedDeviceError } from '../../constants/device.js'

const SYNC_PANEL_URL = new URL('./SyncPanel.vue', import.meta.url)
const WORKSPACE_URL = new URL('../../views/CloudWorkspace.vue', import.meta.url)
const TOPBAR_URL = new URL('../cloud/layout/WorkspaceTopBar.vue', import.meta.url)
const USER_PANEL_URL = new URL('../cloud/UserPanel.vue', import.meta.url)

test('isNoConfirmedDeviceError matches backend missing-device error accurately', () => {
  assert.equal(
    isNoConfirmedDeviceError('没有已确认的设备。请先在网页「设备管理」确认添加一台设备'),
    true
  )
  assert.equal(isNoConfirmedDeviceError('没有已确认设备'), true)
  assert.equal(isNoConfirmedDeviceError('网络异常'), false)
  assert.equal(isNoConfirmedDeviceError(''), false)
})

test('SyncPanel exposes go-add-device CTA on missing-device error and pending badge on device entry', async () => {
  const source = await readFile(SYNC_PANEL_URL, 'utf8')
  assert.match(source, /pendingDeviceCount/)
  assert.match(source, /sync-device-badge/)
  assert.match(source, /needsDevicePairing/)
  assert.match(source, /去添加设备/)
  assert.match(source, /emit\('open-devices'\)/)
})

test('CloudWorkspace, WorkspaceTopBar, and UserPanel wire device entry and pending badge', async () => {
  const [workspace, topbar, userPanel] = await Promise.all([
    readFile(WORKSPACE_URL, 'utf8'),
    readFile(TOPBAR_URL, 'utf8'),
    readFile(USER_PANEL_URL, 'utf8')
  ])

  assert.match(workspace, /:error="syncPanelError"/)
  assert.match(workspace, /daemonSync\.progressView\.value\?\.error/)
  assert.match(workspace, /:pending-device-count="pendingDeviceCount"/)
  assert.match(workspace, /@open-devices="openDevicesPage"/)
  assert.match(workspace, /syncRouter\.stop\(\)/)

  assert.match(topbar, /pendingDeviceCount/)
  assert.match(topbar, /topbar-device-badge/)
  assert.match(topbar, /emit\('open-devices'\)/)

  assert.match(userPanel, /pendingDeviceCount/)
  assert.match(userPanel, /user-device-badge/)
  assert.match(userPanel, /name:\s*'Devices'/)
})
