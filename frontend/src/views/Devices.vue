<template>
  <main class="devices-page">
    <header class="devices-topbar">
      <div class="devices-topbar-left">
        <button type="button" class="devices-nav-btn" @click="goBack">
          <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true">
            <polyline points="15 18 9 12 15 6" />
          </svg>
          <span>返回</span>
        </button>
        <h1 class="devices-title">设备管理</h1>
        <span v-if="pendingCount > 0" class="devices-pending-pill">
          {{ pendingCount }} 台待确认
        </span>
      </div>
      <div class="devices-topbar-right">
        <button type="button" class="devices-nav-btn" @click="router.push({ name: 'Projects' })">
          项目空间
        </button>
        <button type="button" class="devices-nav-btn" title="主题设置" @click="themeStore.openSettings()">
          主题
        </button>
      </div>
    </header>

    <div class="devices-container">
      <DevicePairCard
        :pair-code="pairCode"
        :countdown-text="pairCountdownText"
        :expired="pairCodeExpired"
        :can-copy="canCopyPairCode"
        :action-label="pairActionLabel"
        :issuing="issuingPairCode"
        :copied="copied"
        :error="pairError"
        :server-url="serverOrigin"
        @issue="issuePairCode"
        @copy="copyPairCode"
      />

      <DeviceListCard
        :devices="sortedDevices"
        :pending-count="pendingCount"
        :loading="loading"
        :list-error="listError"
        :confirming-id="confirmingId"
        :revoking-id="revokingId"
        :server-url="serverOrigin"
        @refresh="refreshDevices()"
        @confirm="confirmDevice"
        @revoke="requestRevoke"
      />
    </div>

    <DeviceRevokeDialog
      :open="Boolean(revokeTarget)"
      :device="revokeTarget"
      v-model:reason="revokeReason"
      :busy="Boolean(revokingId)"
      @cancel="cancelRevoke"
      @confirm="confirmRevoke"
    />
  </main>
</template>

<script setup>
// 唯一职责：设备管理页面壳，装配 useDeviceManager 并绑定挂载启动与卸载清理。
import { onBeforeUnmount, onMounted } from 'vue'
import { useRouter } from 'vue-router'
import { ElMessage } from 'element-plus'
import { deviceApi } from '@/api'
import { useThemeStore } from '@/stores/theme'
import { useDeviceManager } from '@/composables/device/useDeviceManager'
import DevicePairCard from '@/components/device/DevicePairCard.vue'
import DeviceListCard from '@/components/device/DeviceListCard.vue'
import DeviceRevokeDialog from '@/components/device/DeviceRevokeDialog.vue'

const router = useRouter()
const themeStore = useThemeStore()
const serverOrigin = typeof window !== 'undefined' && window.location?.origin
  ? window.location.origin
  : ''

const {
  sortedDevices,
  pendingCount,
  loading,
  listError,
  pairCode,
  pairCodeExpired,
  canCopyPairCode,
  pairActionLabel,
  pairCountdownText,
  issuingPairCode,
  pairError,
  copied,
  confirmingId,
  revokingId,
  revokeTarget,
  revokeReason,
  start,
  stop,
  refreshDevices,
  issuePairCode,
  copyPairCode,
  confirmDevice,
  requestRevoke,
  cancelRevoke,
  confirmRevoke
} = useDeviceManager({
  api: deviceApi,
  notify: ElMessage
})

function goBack() {
  if (typeof window !== 'undefined' && window.history.length > 1) {
    router.back()
    return
  }
  router.push({ name: 'Projects' })
}

onMounted(() => {
  void start()
})

onBeforeUnmount(() => {
  stop()
})
</script>

<style scoped>
.devices-page {
  min-height: 100dvh;
  background: var(--theme-bg);
  color: var(--theme-text);
  display: flex;
  flex-direction: column;
}
.devices-topbar {
  position: sticky;
  top: 0;
  z-index: 20;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 12px 24px;
  border-bottom: 1px solid var(--theme-border);
  background: var(--theme-surface);
}
.devices-topbar-left,
.devices-topbar-right {
  display: flex;
  align-items: center;
  gap: 10px;
}
.devices-title {
  margin: 0;
  font-size: 16px;
  font-weight: 700;
  color: var(--theme-text);
}
.devices-pending-pill {
  padding: 2px 9px;
  border-radius: 999px;
  border: 1px solid var(--theme-warning);
  background: color-mix(in srgb, var(--theme-warning) 14%, var(--theme-surface));
  color: var(--theme-warning);
  font-size: 12px;
  font-weight: 600;
}
.devices-nav-btn {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 6px 12px;
  border: 1px solid var(--theme-border);
  border-radius: calc(var(--theme-radius) - 4px);
  background: var(--theme-surface-muted);
  color: var(--theme-text-secondary);
  font-size: 12.5px;
  font-family: inherit;
  cursor: pointer;
}
.devices-nav-btn:hover {
  border-color: var(--theme-accent);
  color: var(--theme-accent);
}
.devices-container {
  width: min(960px, calc(100vw - 32px));
  margin: 24px auto 48px;
  display: flex;
  flex-direction: column;
  gap: 18px;
}
@media (max-width: 640px) {
  .devices-topbar {
    padding: 10px 14px;
  }
  .devices-container {
    width: calc(100vw - 20px);
    margin: 14px auto 32px;
  }
}
</style>
