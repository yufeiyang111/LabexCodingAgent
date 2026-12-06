<template>
  <div class="sync-target-device">
    <label class="sync-target-device-label" for="syncTargetDeviceSelect">{{ copy.label }}</label>
    <select
      id="syncTargetDeviceSelect"
      class="sync-target-device-select"
      :value="currentValue"
      :disabled="isDisabled"
      @change="onChange"
    >
      <option value="">{{ copy.autoOption }}</option>
      <option v-for="item in options" :key="item.deviceId" :value="item.deviceId">
        {{ item.label }}
      </option>
    </select>
    <span v-if="saving" class="sync-target-device-state">{{ copy.saving }}</span>
    <span v-if="hintText" class="sync-target-device-hint" :class="{ 'is-error': Boolean(error) }">
      {{ hintText }}
    </span>
  </div>
</template>

<script setup>
// 唯一职责：同步目标设备下拉选择器（FR-T-09），纯展示 + 事件上抛，不含投递逻辑。
// 边界：选项与当前值由父组件传入；本组件不读接口、不推导"该同步到哪台"。
import { computed } from 'vue'

import { SYNC_TARGET_DEVICE_COPY } from '../../constants/sync.js'

const props = defineProps({
  /** 已确认设备：[{ deviceId, label, online }]，由 useSyncTargetDevice 投影。 */
  options: { type: Array, default: () => [] },
  /** 当前显式选择的 deviceId；null 表示自动。 */
  modelValue: { type: String, default: null },
  saving: { type: Boolean, default: false },
  loading: { type: Boolean, default: false },
  error: { type: String, default: '' },
  disabled: { type: Boolean, default: false }
})

const emit = defineEmits(['update:modelValue', 'change'])

const copy = SYNC_TARGET_DEVICE_COPY

const isDisabled = computed(() => props.disabled || props.saving || props.loading || props.options.length === 0)
const currentValue = computed(() => props.modelValue ?? '')
const hintText = computed(() => {
  if (props.error) return copy.errorPrefix + props.error
  if (props.loading) return ''
  if (!props.options.length) return copy.empty
  if (!currentValue.value) return copy.autoHint
  return ''
})

function onChange(event) {
  const next = event.target.value === '' ? null : event.target.value
  emit('update:modelValue', next)
  emit('change', next)
}
</script>

<style scoped>
.sync-target-device {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  margin: 10px 0 2px;
}
.sync-target-device-label {
  font-size: 12px;
  color: var(--theme-text-secondary);
}
.sync-target-device-select {
  min-width: 180px;
  padding: 4px 8px;
  font-size: 12px;
  border-radius: calc(var(--theme-radius) / 2);
  border: 1px solid var(--theme-border);
  background: var(--theme-surface);
  color: var(--theme-text);
}
.sync-target-device-select:disabled {
  opacity: 0.6;
  cursor: not-allowed;
}
.sync-target-device-state,
.sync-target-device-hint {
  font-size: 11px;
  color: var(--theme-text-muted);
}
.sync-target-device-hint.is-error {
  color: var(--theme-danger);
}
</style>
