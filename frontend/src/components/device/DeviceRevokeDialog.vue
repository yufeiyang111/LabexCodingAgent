<template>
  <div v-if="open" class="device-revoke-dialog">
    <div class="device-dialog-backdrop" @click="!busy && emit('cancel')"></div>
    <div class="device-dialog" role="dialog" aria-modal="true" aria-labelledby="device-revoke-title">
      <header class="device-dialog-head">
        <h3 id="device-revoke-title">确认吊销设备</h3>
        <button type="button" class="device-dialog-close" title="关闭" :disabled="busy" @click="emit('cancel')">×</button>
      </header>

      <p class="device-dialog-warning">
        吊销后该设备立即被踢下线，需要重新配对。
      </p>

      <div v-if="device" class="device-dialog-target">
        <strong>{{ device.deviceName || device.hostname || '未命名设备' }}</strong>
        <span>主机名：{{ device.hostname || '-' }}</span>
      </div>

      <label class="device-dialog-field">
        <span>吊销原因（可选）</span>
        <input
          type="text"
          class="device-dialog-input"
          :value="reason"
          :disabled="busy"
          placeholder="例如：更换电脑或不再信任此设备"
          @input="emit('update:reason', $event.target.value)"
        />
      </label>

      <footer class="device-dialog-actions">
        <button type="button" class="device-dialog-btn" :disabled="busy" @click="emit('cancel')">取消</button>
        <button type="button" class="device-dialog-btn is-danger" :disabled="busy" @click="emit('confirm')">
          {{ busy ? '正在吊销…' : '确认吊销' }}
        </button>
      </footer>
    </div>
  </div>
</template>

<script setup>
// 唯一职责：吊销设备的二次确认弹窗，提示立即踢线后果并上抛确认或取消动作。
defineProps({
  open: { type: Boolean, default: false },
  device: { type: Object, default: null },
  reason: { type: String, default: '' },
  busy: { type: Boolean, default: false }
})

const emit = defineEmits(['cancel', 'confirm', 'update:reason'])
</script>

<style scoped>
.device-revoke-dialog {
  position: fixed;
  inset: 0;
  z-index: 3000;
  display: flex;
  align-items: center;
  justify-content: center;
}
.device-dialog-backdrop {
  position: absolute;
  inset: 0;
  background: color-mix(in srgb, var(--theme-text) 42%, transparent);
}
.device-dialog {
  position: relative;
  width: min(460px, calc(100vw - 32px));
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding: 18px 20px;
  border-radius: var(--theme-radius);
  border: 1px solid var(--theme-border);
  background: var(--theme-surface);
  color: var(--theme-text);
  box-shadow: var(--theme-shadow);
}
.device-dialog-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}
.device-dialog-head h3 {
  margin: 0;
  font-size: 15px;
  font-weight: 700;
}
.device-dialog-close {
  border: none;
  background: transparent;
  color: var(--theme-text-muted);
  font-size: 18px;
  line-height: 1;
  cursor: pointer;
}
.device-dialog-close:hover:not(:disabled) {
  color: var(--theme-text);
}
.device-dialog-warning {
  margin: 0;
  padding: 10px 12px;
  border-radius: calc(var(--theme-radius) - 5px);
  border: 1px solid var(--theme-danger);
  background: color-mix(in srgb, var(--theme-danger) 10%, var(--theme-surface));
  color: var(--theme-danger);
  font-size: 13px;
  line-height: 1.5;
  font-weight: 500;
}
.device-dialog-target {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 10px 12px;
  border-radius: calc(var(--theme-radius) - 5px);
  border: 1px solid var(--theme-border);
  background: var(--theme-surface-muted);
  font-size: 12.5px;
  color: var(--theme-text-secondary);
}
.device-dialog-target strong {
  font-size: 13.5px;
  color: var(--theme-text);
}
.device-dialog-field {
  display: flex;
  flex-direction: column;
  gap: 6px;
  font-size: 12.5px;
  color: var(--theme-text-secondary);
}
.device-dialog-input {
  padding: 8px 10px;
  border-radius: calc(var(--theme-radius) - 5px);
  border: 1px solid var(--theme-border);
  background: var(--theme-surface-muted);
  color: var(--theme-text);
  font-size: 13px;
  font-family: inherit;
  outline: none;
}
.device-dialog-input:focus {
  border-color: var(--theme-accent);
}
.device-dialog-actions {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  margin-top: 4px;
}
.device-dialog-btn {
  padding: 7px 14px;
  border-radius: calc(var(--theme-radius) - 4px);
  border: 1px solid var(--theme-border);
  background: var(--theme-surface-muted);
  color: var(--theme-text);
  font-size: 12.5px;
  font-family: inherit;
  cursor: pointer;
}
.device-dialog-btn.is-danger {
  border-color: var(--theme-danger);
  background: var(--theme-danger);
  color: var(--theme-accent-contrast);
  font-weight: 600;
}
.device-dialog-btn:disabled {
  opacity: 0.6;
  cursor: not-allowed;
}
</style>
