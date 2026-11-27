// 唯一职责：管理项目在云端的自动同步档位（L1/L2）与连续失败降级状态（FR-T-04）。
// 边界：档位权威事实在服务端数据库；本 composable 只做读取、切换与将 status 中的降级变化投影到 UI。

import { computed, ref } from 'vue'

import { SYNC_TIERS } from '../../constants/sync.js'

function errorMessage(error) {
  return error instanceof Error ? error.message : String(error)
}

/**
 * @param {object} options
 * @param {object} options.api 需提供 getSettings(workspaceId) 与 updateSettings(workspaceId, payload)
 */
export function useAutoSyncSetting(options = {}) {
  const api = options.api ?? {}
  const syncTier = ref(SYNC_TIERS.MANUAL)
  const loading = ref(false)
  const saving = ref(false)
  const downgraded = ref(false)
  const consecutiveFailures = ref(0)
  const maxConsecutiveFailures = ref(3)
  const lastAutoSyncError = ref('')
  const loadError = ref('')

  const enabled = computed(() => syncTier.value === SYNC_TIERS.AUTO)
  const busy = computed(() => loading.value || saving.value)

  function applySnapshot(snapshot = {}) {
    const rawTier = String(snapshot?.syncTier ?? SYNC_TIERS.MANUAL).toUpperCase()
    syncTier.value = rawTier === SYNC_TIERS.AUTO ? SYNC_TIERS.AUTO : SYNC_TIERS.MANUAL
    downgraded.value = Boolean(snapshot?.autoSyncDowngraded ?? snapshot?.downgraded)
    consecutiveFailures.value = Number(snapshot?.consecutiveFailures ?? 0) || 0
    if (snapshot?.maxConsecutiveFailures ?? snapshot?.autoSyncMaxFailures) {
      maxConsecutiveFailures.value = Number(snapshot?.maxConsecutiveFailures ?? snapshot?.autoSyncMaxFailures) || 3
    }
    lastAutoSyncError.value = snapshot?.lastAutoSyncError ?? snapshot?.autoSyncError ?? ''
  }

  /** 从云端加载项目同步档位（挂载、切项目、切换后刷新或 Agent 完成后调用）。 */
  async function load(projectId) {
    if (!projectId || typeof api.getSettings !== 'function') {
      return null
    }
    loading.value = true
    loadError.value = ''
    try {
      const response = await api.getSettings(projectId)
      const data = response?.data ?? response
      applySnapshot(data)
      return data
    } catch (error) {
      loadError.value = errorMessage(error)
      return null
    } finally {
      loading.value = false
    }
  }

  /**
   * 切换项目同步档位：传 'L2' 开启自动同步，传 'L1' 即时关闭并撤销自动排队。
   * 仅在服务端落库成功后更新本地状态，避免界面显示已开启而云端未持久化。
   */
  async function setTier(projectId, targetTier) {
    if (!projectId || typeof api.updateSettings !== 'function') {
      return null
    }
    const normalized = String(targetTier).toUpperCase() === SYNC_TIERS.AUTO
      ? SYNC_TIERS.AUTO
      : SYNC_TIERS.MANUAL
    saving.value = true
    loadError.value = ''
    try {
      const response = await api.updateSettings(projectId, { syncTier: normalized })
      const data = response?.data ?? response
      applySnapshot(data)
      return data
    } catch (error) {
      loadError.value = errorMessage(error)
      throw error
    } finally {
      saving.value = false
    }
  }

  /** 从 GET /sync/{ws}/status 响应同步降级状态。 */
  function syncFromStatus(status) {
    if (!status || status.syncTier == null) {
      return
    }
    applySnapshot(status)
  }

  function reset() {
    syncTier.value = SYNC_TIERS.MANUAL
    loading.value = false
    saving.value = false
    downgraded.value = false
    consecutiveFailures.value = 0
    lastAutoSyncError.value = ''
    loadError.value = ''
  }

  return {
    syncTier,
    enabled,
    loading,
    saving,
    busy,
    downgraded,
    consecutiveFailures,
    maxConsecutiveFailures,
    lastAutoSyncError,
    loadError,
    load,
    setTier,
    syncFromStatus,
    reset
  }
}
