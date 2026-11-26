<template>
  <div v-if="open" class="sync-executor-confirm-dialog">
    <div class="sync-dialog-backdrop" @click="emit('cancel')"></div>
    <div class="sync-dialog" role="dialog" aria-modal="true" aria-labelledby="sync-confirm-title">
      <header class="sync-dialog-head">
        <h3 id="sync-confirm-title">{{ titleText }}</h3>
        <button type="button" class="sync-dialog-close" title="关闭" @click="emit('cancel')">×</button>
      </header>

      <p v-if="isOfflineSwitch" class="sync-confirm-warning">
        {{ message }}
      </p>
      <p v-else class="sync-dialog-hint">
        {{ message }}
      </p>

      <p v-if="detailNote" class="sync-confirm-note">
        {{ detailNote }}
      </p>

      <footer class="sync-dialog-actions">
        <button
          v-if="!isUnsupported"
          type="button"
          class="sync-dialog-btn"
          data-action="cancel"
          @click="emit('cancel')"
        >
          取消
        </button>
        <button
          v-if="reason === 'first-use-choose'"
          type="button"
          class="sync-dialog-btn"
          data-action="browser"
          @click="emit('choose', 'browser')"
        >
          继续用浏览器写盘
        </button>
        <button
          v-if="primaryActionLabel"
          type="button"
          class="sync-dialog-btn is-primary"
          :data-action="primaryActionExecutor || 'ack'"
          @click="onPrimary"
        >
          {{ primaryActionLabel }}
        </button>
      </footer>
    </div>
  </div>
</template>

<script setup>
// 唯一职责：在页面内弹窗确认同步执行主体或降级切换，避免阻塞性 window.confirm。
import { computed } from 'vue'

const props = defineProps({
  open: { type: Boolean, default: false },
  reason: { type: String, default: '' },
  message: { type: String, default: '' },
  directoryName: { type: String, default: '' }
})

const emit = defineEmits(['choose', 'cancel'])

const isOfflineSwitch = computed(() => props.reason === 'daemon-offline-must-confirm')
const isUnsupported = computed(() => props.reason === 'unsupported')

const titleText = computed(() => {
  if (props.reason === 'first-use-choose') return '选择同步方式'
  if (props.reason === 'daemon-offline-must-confirm') return '桌面端已离线，需要手动切换'
  if (props.reason === 'browser-unsupported-must-confirm') return '改用桌面端同步'
  if (props.reason === 'unsupported') return '暂不支持同步到本地'
  return '确认同步方式'
})

const detailNote = computed(() => {
  if (props.reason === 'first-use-choose') {
    return '桌面端直接写盘速度更快；若改用浏览器写盘，需要在浏览器中单独授权目标目录。'
  }
  if (props.reason === 'daemon-offline-must-confirm') {
    return props.directoryName
      ? `浏览器同步将写入当前浏览器目录「${props.directoryName}」（与桌面端绑定目录独立）。不会在未确认时自动切换。`
      : '浏览器同步写入的是浏览器当场选择的目录，与桌面端绑定目录可能不同，不会在未确认时自动切换。'
  }
  return ''
})

const primaryActionExecutor = computed(() => {
  if (props.reason === 'first-use-choose' || props.reason === 'browser-unsupported-must-confirm') {
    return 'daemon'
  }
  if (props.reason === 'daemon-offline-must-confirm') {
    return 'browser'
  }
  return null
})

const primaryActionLabel = computed(() => {
  if (props.reason === 'first-use-choose') return '使用桌面端同步'
  if (props.reason === 'daemon-offline-must-confirm') return '改用浏览器写盘'
  if (props.reason === 'browser-unsupported-must-confirm') return '改用桌面端同步'
  if (props.reason === 'unsupported') return '知道了'
  return '确认'
})

function onPrimary() {
  if (primaryActionExecutor.value) {
    emit('choose', primaryActionExecutor.value)
    return
  }
  emit('cancel')
}
</script>

<style scoped>
.sync-executor-confirm-dialog {
  position: fixed;
  inset: 0;
  z-index: 3000;
  display: flex;
  align-items: center;
  justify-content: center;
}
.sync-dialog-backdrop {
  position: absolute;
  inset: 0;
  background: color-mix(in srgb, var(--theme-text) 42%, transparent);
}
.sync-dialog {
  position: relative;
  width: min(480px, calc(100vw - 32px));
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
.sync-dialog-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}
.sync-dialog-head h3 {
  margin: 0;
  font-size: 14.5px;
  font-weight: 700;
}
.sync-dialog-close {
  border: none;
  background: transparent;
  color: var(--theme-text-muted);
  font-size: 18px;
  line-height: 1;
  cursor: pointer;
}
.sync-dialog-close:hover {
  color: var(--theme-text);
}
.sync-dialog-hint {
  margin: 0;
  font-size: 13px;
  line-height: 1.6;
  color: var(--theme-text);
}
.sync-confirm-warning {
  margin: 0;
  padding: 10px 12px;
  border-radius: calc(var(--theme-radius) - 5px);
  border: 1px solid var(--theme-danger);
  background: color-mix(in srgb, var(--theme-danger) 10%, var(--theme-surface));
  color: var(--theme-danger);
  font-size: 13px;
  line-height: 1.55;
  font-weight: 500;
}
.sync-confirm-note {
  margin: 0;
  padding: 8px 10px;
  border-radius: calc(var(--theme-radius) - 5px);
  border: 1px solid var(--theme-border);
  background: var(--theme-surface-muted);
  color: var(--theme-text-secondary);
  font-size: 12px;
  line-height: 1.55;
}
.sync-dialog-actions {
  display: flex;
  justify-content: flex-end;
  flex-wrap: wrap;
  gap: 8px;
  margin-top: 2px;
}
.sync-dialog-btn {
  padding: 6px 14px;
  border-radius: calc(var(--theme-radius) - 4px);
  border: 1px solid var(--theme-border);
  background: var(--theme-surface-muted);
  color: var(--theme-text);
  font-size: 12px;
  font-family: inherit;
  cursor: pointer;
}
.sync-dialog-btn:hover {
  border-color: var(--theme-accent);
  color: var(--theme-accent);
}
.sync-dialog-btn.is-primary {
  border-color: var(--theme-accent);
  background: var(--theme-accent);
  color: var(--theme-accent-contrast);
  font-weight: 600;
}
.sync-dialog-btn.is-primary:hover {
  background: var(--theme-accent-strong);
  color: var(--theme-accent-contrast);
}
</style>
