// 唯一职责：管理"同步到哪台设备"的显式选择（FR-T-09），对齐设备列表与云端设置。
// 边界：目标设备的权威事实在服务端 t_agent_project_sync_setting.target_device_id；
// 本 composable 只做读取、切换与把设备列表投影成下拉选项，不推导投递规则。

import { computed, ref } from 'vue'

import { SYNC_TARGET_DEVICE_COPY } from '../../constants/sync.js'

function errorMessage(error) {
  return error instanceof Error ? error.message : String(error)
}

/**
 * @param {object} options
 * @param {object} options.api 需提供 getSettings(workspaceId) 与 updateTargetDevice(workspaceId, deviceId)
 * @param {object} options.deviceApi 需提供 list()，返回当前用户的设备列表
 */
export function useSyncTargetDevice(options = {}) {
  const api = options.api ?? {}
  const deviceApi = options.deviceApi ?? {}

  const devices = ref([])
  const selectedDeviceId = ref(null)
  const loading = ref(false)
  const saving = ref(false)
  const error = ref('')

  /** 只暴露已确认（active）的设备：pending/revoked 选了也投递不了。 */
  const options_ = computed(() =>
    devices.value
      .filter(device => String(device?.status ?? '').toLowerCase() === 'active')
      .map(device => ({
        deviceId: device.deviceId,
        label: device.online
          ? device.deviceName || device.deviceId
          : (device.deviceName || device.deviceId) + SYNC_TARGET_DEVICE_COPY.offlineSuffix,
        online: Boolean(device.online)
      }))
  )

  const hasChoice = computed(() => options_.value.length > 0)
  const isExplicit = computed(() => Boolean(selectedDeviceId.value))

  function applySnapshot(snapshot = {}) {
    const value = snapshot?.targetDeviceId
    selectedDeviceId.value = value == null || String(value).trim() === '' ? null : String(value)
  }

  /** 读取设备列表与当前选择（挂载、切项目时调用）。 */
  async function load(projectId) {
    if (!projectId) {
      return
    }
    loading.value = true
    error.value = ''
    try {
      const [listResponse, settingResponse] = await Promise.all([
        typeof deviceApi.list === 'function' ? deviceApi.list() : null,
        typeof api.getSettings === 'function' ? api.getSettings(projectId) : null
      ])
      const list = listResponse?.data ?? listResponse
      devices.value = Array.isArray(list) ? list : []
      if (settingResponse) {
        applySnapshot(settingResponse?.data ?? settingResponse)
      }
    } catch (caught) {
      error.value = errorMessage(caught)
    } finally {
      loading.value = false
    }
  }

  /**
   * 切换目标设备。传 null 表示恢复自动选择。
   * 仅在服务端落库成功后更新本地状态，避免界面显示已切换而云端没记住。
   */
  async function select(projectId, deviceId) {
    if (!projectId || typeof api.updateTargetDevice !== 'function') {
      return null
    }
    saving.value = true
    error.value = ''
    try {
      const response = await api.updateTargetDevice(projectId, deviceId ?? null)
      const data = response?.data ?? response
      applySnapshot(data)
      return data
    } catch (caught) {
      error.value = errorMessage(caught)
      throw caught
    } finally {
      saving.value = false
    }
  }

  function reset() {
    devices.value = []
    selectedDeviceId.value = null
    loading.value = false
    saving.value = false
    error.value = ''
  }

  return {
    devices,
    deviceOptions: options_,
    selectedDeviceId,
    hasChoice,
    isExplicit,
    loading,
    saving,
    error,
    load,
    select,
    applySnapshot,
    reset
  }
}
