<template>
  <section class="device-list-card">
    <header class="device-list-head">
      <div class="device-list-title">
        <h2>我的设备</h2>
        <span class="device-count-pill">{{ devices.length }} 台</span>
        <span v-if="pendingCount > 0" class="device-pending-alert">
          {{ pendingCount }} 台待确认
        </span>
      </div>
      <div class="device-list-tools">
        <span class="device-poll-note">每 4 秒自动刷新</span>
        <button
          type="button"
          class="device-btn"
          :disabled="loading"
          @click="emit('refresh')"
        >
          {{ loading ? '刷新中…' : '立即刷新' }}
        </button>
      </div>
    </header>

    <div v-if="listError" class="device-list-error" role="alert">
      刷新设备列表失败：{{ listError }}
    </div>

    <div v-if="loading && devices.length === 0" class="device-empty-loading">
      正在加载设备列表…
    </div>

    <DeviceSetupGuide v-else-if="devices.length === 0" :server-url="serverUrl" />

    <ul v-else class="device-rows">
      <li
        v-for="device in devices"
        :key="device.deviceId"
        class="device-row"
        :class="{
          'is-pending': device.status === DEVICE_STATUS.PENDING,
          'is-revoked': device.status === DEVICE_STATUS.REVOKED
        }"
      >
        <div class="device-row-main">
          <div class="device-row-top">
            <span
              class="device-online-dot"
              :class="device.online ? 'is-online' : 'is-offline'"
              :title="device.online ? '在线' : '离线'"
              :aria-label="device.online ? '在线' : '离线'"
            ></span>
            <strong class="device-name">{{ device.deviceName || device.hostname || '未命名设备' }}</strong>
            <span class="device-status-pill" :class="'is-' + device.status">
              {{ deviceStatusLabel(device.status) }}
            </span>
            <span class="device-presence-text" :class="{ 'is-online': device.online }">
              {{ device.online ? '在线' : '离线' }}
            </span>
          </div>

          <div class="device-row-meta">
            <span>系统：{{ deviceOsLabel(device.os) }}<span v-if="device.osVersion">（{{ device.osVersion }}）</span></span>
            <span>主机名：{{ device.hostname || '-' }}</span>
            <span>daemon 版本：{{ device.daemonVersion || '-' }}</span>
            <span>最近心跳：{{ formatDeviceTime(device.lastSeenAt) }}</span>
          </div>

          <div v-if="device.status === DEVICE_STATUS.PENDING" class="device-pending-hint">
            已完成配对码注册，请核对主机名后点击右侧「确认添加」，确认前该设备无法建立同步连接。
          </div>

          <div v-else-if="device.status === DEVICE_STATUS.REVOKED" class="device-revoked-meta">
            已于 {{ formatDeviceTime(device.revokedAt) }} 吊销<template v-if="device.revokeReason"> · 原因：{{ device.revokeReason }}</template>
          </div>
        </div>

        <div class="device-row-actions">
          <button
            v-if="canConfirmDevice(device)"
            type="button"
            class="device-btn is-primary"
            :disabled="confirmingId === device.deviceId"
            @click="emit('confirm', device.deviceId)"
          >
            {{ confirmingId === device.deviceId ? '确认中…' : '确认添加' }}
          </button>
          <button
            v-if="canRevokeDevice(device)"
            type="button"
            class="device-btn is-danger"
            :disabled="revokingId === device.deviceId"
            @click="emit('revoke', device)"
          >
            {{ revokingId === device.deviceId ? '吊销中…' : '吊销' }}
          </button>
        </div>
      </li>
    </ul>
  </section>
</template>

<script setup>
// 唯一职责：渲染设备列表、pending 确认突出引导并上抛刷新/确认/吊销事件。
import DeviceSetupGuide from './DeviceSetupGuide.vue'
import {
  DEVICE_STATUS,
  deviceOsLabel,
  deviceStatusLabel
} from '@/constants/device'
import {
  canConfirmDevice,
  canRevokeDevice,
  formatDeviceTime
} from '@/composables/device/deviceHelpers'

defineProps({
  devices: { type: Array, default: () => [] },
  pendingCount: { type: Number, default: 0 },
  loading: { type: Boolean, default: false },
  listError: { type: String, default: '' },
  confirmingId: { type: String, default: '' },
  revokingId: { type: String, default: '' },
  serverUrl: { type: String, default: '' }
})

const emit = defineEmits(['refresh', 'confirm', 'revoke'])
</script>

<style scoped>
.device-list-card {
  display: flex;
  flex-direction: column;
  gap: 14px;
  padding: 18px 20px;
  border: 1px solid var(--theme-border);
  border-radius: var(--theme-radius);
  background: var(--theme-surface);
  color: var(--theme-text);
}
.device-list-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}
.device-list-title {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.device-list-title h2 {
  margin: 0;
  font-size: 16px;
  font-weight: 700;
  color: var(--theme-text);
}
.device-count-pill {
  padding: 2px 8px;
  border-radius: 999px;
  border: 1px solid var(--theme-border);
  background: var(--theme-surface-muted);
  color: var(--theme-text-secondary);
  font-size: 12px;
}
.device-pending-alert {
  padding: 2px 9px;
  border-radius: 999px;
  border: 1px solid var(--theme-warning);
  background: color-mix(in srgb, var(--theme-warning) 14%, var(--theme-surface));
  color: var(--theme-warning);
  font-size: 12px;
  font-weight: 600;
}
.device-list-tools {
  display: flex;
  align-items: center;
  gap: 10px;
}
.device-poll-note {
  font-size: 12px;
  color: var(--theme-text-muted);
}
.device-list-error {
  padding: 9px 12px;
  border-radius: calc(var(--theme-radius) - 5px);
  border: 1px solid var(--theme-danger);
  background: color-mix(in srgb, var(--theme-danger) 10%, var(--theme-surface));
  color: var(--theme-danger);
  font-size: 12.5px;
}
.device-empty-loading {
  padding: 28px 12px;
  text-align: center;
  font-size: 13px;
  color: var(--theme-text-muted);
}
.device-rows {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.device-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 14px;
  padding: 14px 16px;
  border-radius: calc(var(--theme-radius) - 3px);
  border: 1px solid var(--theme-border);
  background: var(--theme-surface-muted);
}
.device-row.is-pending {
  border-color: var(--theme-warning);
  background: color-mix(in srgb, var(--theme-warning) 8%, var(--theme-surface));
}
.device-row.is-revoked {
  opacity: 0.72;
}
.device-row-main {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 7px;
}
.device-row-top {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.device-online-dot {
  width: 9px;
  height: 9px;
  border-radius: 50%;
  flex-shrink: 0;
  background: var(--theme-text-muted);
}
.device-online-dot.is-online {
  background: var(--theme-success);
  box-shadow: 0 0 0 3px color-mix(in srgb, var(--theme-success) 24%, transparent);
}
.device-name {
  font-size: 14px;
  color: var(--theme-text);
}
.device-status-pill {
  padding: 2px 8px;
  border-radius: 999px;
  font-size: 11.5px;
  font-weight: 600;
  border: 1px solid var(--theme-border);
  color: var(--theme-text-secondary);
}
.device-status-pill.is-pending {
  border-color: var(--theme-warning);
  background: color-mix(in srgb, var(--theme-warning) 16%, var(--theme-surface));
  color: var(--theme-warning);
}
.device-status-pill.is-active {
  border-color: var(--theme-success);
  color: var(--theme-success);
}
.device-status-pill.is-revoked {
  border-color: var(--theme-danger);
  color: var(--theme-danger);
}
.device-presence-text {
  font-size: 12px;
  color: var(--theme-text-muted);
}
.device-presence-text.is-online {
  color: var(--theme-success);
  font-weight: 600;
}
.device-row-meta {
  display: flex;
  flex-wrap: wrap;
  gap: 6px 18px;
  font-size: 12px;
  color: var(--theme-text-secondary);
}
.device-pending-hint {
  font-size: 12px;
  color: var(--theme-warning);
  line-height: 1.5;
}
.device-revoked-meta {
  font-size: 12px;
  color: var(--theme-text-muted);
}
.device-row-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}
.device-btn {
  padding: 6px 13px;
  border-radius: calc(var(--theme-radius) - 4px);
  border: 1px solid var(--theme-border);
  background: var(--theme-surface);
  color: var(--theme-text);
  font-size: 12.5px;
  font-weight: 500;
  font-family: inherit;
  cursor: pointer;
  white-space: nowrap;
}
.device-btn:hover:not(:disabled) {
  border-color: var(--theme-accent);
  color: var(--theme-accent);
}
.device-btn.is-primary {
  border-color: var(--theme-accent);
  background: var(--theme-accent);
  color: var(--theme-accent-contrast);
  font-weight: 600;
}
.device-btn.is-primary:hover:not(:disabled) {
  background: var(--theme-accent-strong);
  border-color: var(--theme-accent-strong);
  color: var(--theme-accent-contrast);
}
.device-btn.is-danger:hover:not(:disabled) {
  border-color: var(--theme-danger);
  color: var(--theme-danger);
}
.device-btn:disabled {
  opacity: 0.6;
  cursor: not-allowed;
}
@media (max-width: 720px) {
  .device-row {
    flex-direction: column;
    align-items: flex-start;
  }
  .device-row-actions {
    width: 100%;
    justify-content: flex-end;
  }
}
</style>
