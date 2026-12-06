import assert from 'node:assert/strict'
import test from 'node:test'

import { SYNC_TARGET_DEVICE_COPY } from '../../constants/sync.js'
import { useSyncTargetDevice } from './useSyncTargetDevice.js'

const ACTIVE = { status: 'active' }

function device(overrides) {
  return { deviceId: 'dev-a', deviceName: '书房 PC', status: 'active', online: true, ...overrides }
}

test('useSyncTargetDevice only offers confirmed devices and marks offline ones', async () => {
  const api = { async getSettings() { return { data: { targetDeviceId: null } } } }
  const deviceApi = {
    async list() {
      return {
        data: [
          device({ deviceId: 'dev-a', deviceName: '书房 PC', online: true }),
          device({ deviceId: 'dev-b', deviceName: '客厅 PC', online: false }),
          device({ deviceId: 'dev-pending', deviceName: '未确认', status: 'pending', online: false }),
          device({ deviceId: 'dev-revoked', deviceName: '已吊销', status: 'revoked', online: false })
        ]
      }
    }
  }
  const target = useSyncTargetDevice({ api, deviceApi })

  await target.load(42)

  const ids = target.deviceOptions.value.map(option => option.deviceId)
  assert.deepEqual(ids, ['dev-a', 'dev-b'], 'pending / revoked 设备不得出现在可选项中')
  const offline = target.deviceOptions.value.find(option => option.deviceId === 'dev-b')
  assert.ok(offline.label.endsWith(SYNC_TARGET_DEVICE_COPY.offlineSuffix),
    '离线设备必须显式标注，否则用户以为它会立即收到')
  assert.equal(target.selectedDeviceId.value, null, '未选择时必须是自动模式')
  assert.equal(target.isExplicit.value, false)
})

test('useSyncTargetDevice reads the persisted selection from settings', async () => {
  const api = { async getSettings() { return { data: { targetDeviceId: 'dev-b' } } } }
  const deviceApi = { async list() { return { data: [device({ deviceId: 'dev-b', deviceName: '客厅 PC' })] } } }
  const target = useSyncTargetDevice({ api, deviceApi })

  await target.load(42)

  assert.equal(target.selectedDeviceId.value, 'dev-b')
  assert.equal(target.isExplicit.value, true)
})

test('useSyncTargetDevice updates local state only after the server persists', async () => {
  let persisted = null
  const api = {
    async getSettings() { return { data: { targetDeviceId: null } } },
    async updateTargetDevice(workspaceId, deviceId) {
      persisted = { workspaceId, deviceId }
      return { data: { targetDeviceId: deviceId } }
    }
  }
  const deviceApi = { async list() { return { data: [device({})] } } }
  const target = useSyncTargetDevice({ api, deviceApi })
  await target.load(42)

  await target.select(42, 'dev-a')
  assert.deepEqual(persisted, { workspaceId: 42, deviceId: 'dev-a' })
  assert.equal(target.selectedDeviceId.value, 'dev-a')

  await target.select(42, null)
  assert.equal(persisted.deviceId, null, '选择 null 必须原样传给服务端以清除选择')
  assert.equal(target.selectedDeviceId.value, null)
})

test('useSyncTargetDevice surfaces a persist failure and keeps the previous selection', async () => {
  const api = {
    async getSettings() { return { data: { targetDeviceId: 'dev-a' } } },
    async updateTargetDevice() { throw new Error('设备不存在或尚未确认') }
  }
  const deviceApi = { async list() { return { data: [device({}), device({ deviceId: 'dev-b' })] } } }
  const target = useSyncTargetDevice({ api, deviceApi })
  await target.load(42)

  await assert.rejects(() => target.select(42, 'dev-b'), /尚未确认/)
  assert.equal(target.selectedDeviceId.value, 'dev-a', '保存失败时不得把界面改成新值')
  assert.match(target.error.value, /尚未确认/)
  assert.equal(target.saving.value, false)
})

test('useSyncTargetDevice tolerates a device list without any confirmed device', async () => {
  const api = { async getSettings() { return { data: {} } } }
  const deviceApi = { async list() { return { data: [] } } }
  const target = useSyncTargetDevice({ api, deviceApi })

  await target.load(42)

  assert.equal(target.hasChoice.value, false)
  assert.equal(target.deviceOptions.value.length, 0)
})
