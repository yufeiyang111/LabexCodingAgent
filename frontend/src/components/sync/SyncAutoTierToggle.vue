<template>
  <div class="sync-auto-tier" :class="{ 'is-enabled': isAuto, 'is-downgraded': downgraded, 'is-error': Boolean(error) }">
    <div class="sync-auto-row">
      <div class="sync-auto-meta">
        <div class="sync-auto-title-row">
          <span class="sync-auto-title">{{ SYNC_AUTO_COPY.title }}</span>
          <span class="sync-auto-badge" :class="{ 'is-l2': isAuto }">
            {{ isAuto ? SYNC_AUTO_COPY.tierL2Label : SYNC_AUTO_COPY.tierL1Label }}
          </span>
          <span v-if="downgraded" class="sync-auto-downgrade-tag">
            {{ SYNC_AUTO_COPY.downgradedBadge }}
          </span>
        </div>
        <span class="sync-auto-hint">
          {{ statusHint }}
        </span>
      </div>
      <button
        type="button"
        role="switch"
        class="sync-auto-switch"
        :class="{ 'is-checked': isAuto }"
        :aria-checked="String(isAuto)"
        :aria-label="SYNC_AUTO_COPY.title"
        :disabled="disabled || loading || saving"
        @click="handleToggle"
      >
        <span class="sync-auto-thumb" />
      </button>
    </div>
    <p v-if="error" class="sync-auto-feedback is-error">
      {{ SYNC_AUTO_COPY.saveErrorPrefix }}{{ error }}
    </p>
    <p v-else-if="downgraded && downgradeReason" class="sync-auto-feedback is-downgraded">
      {{ downgradeReason }}
    </p>
  </div>
</template>

<script setup>
import { computed } from 'vue'

import { SYNC_AUTO_COPY, SYNC_TIERS } from '@/constants/sync'

const props = defineProps({
  syncTier: { type: String, default: SYNC_TIERS.MANUAL },
  loading: { type: Boolean, default: false },
  saving: { type: Boolean, default: false },
  downgraded: { type: Boolean, default: false },
  downgradeReason: { type: String, default: '' },
  error: { type: String, default: '' },
  disabled: { type: Boolean, default: false }
})

const emit = defineEmits(['toggle'])

const isAuto = computed(() => props.syncTier === SYNC_TIERS.AUTO)
const statusHint = computed(() => {
  if (props.saving) return SYNC_AUTO_COPY.updatingLabel
  if (props.loading) return SYNC_AUTO_COPY.loadingLabel
  return isAuto.value ? SYNC_AUTO_COPY.enabledHint : SYNC_AUTO_COPY.disabledHint
})

function handleToggle() {
  if (props.disabled || props.loading || props.saving) {
    return
  }
  emit('toggle', isAuto.value ? SYNC_TIERS.MANUAL : SYNC_TIERS.AUTO)
}
</script>

<style scoped>
.sync-auto-tier {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 8px 14px;
  border-bottom: 1px solid var(--theme-border);
  background: var(--theme-surface-muted);
  flex-shrink: 0;
}
.sync-auto-tier.is-downgraded,
.sync-auto-tier.is-error {
  border-bottom-color: var(--theme-danger);
}
.sync-auto-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
}
.sync-auto-meta {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}
.sync-auto-title-row {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}
.sync-auto-title {
  font-size: 12px;
  font-weight: 600;
  color: var(--theme-text);
}
.sync-auto-badge {
  padding: 1px 6px;
  border-radius: 999px;
  border: 1px solid var(--theme-border);
  background: var(--theme-surface);
  color: var(--theme-text-secondary);
  font-size: 10.5px;
  font-weight: 600;
}
.sync-auto-badge.is-l2 {
  border-color: var(--theme-accent);
  background: var(--theme-accent-soft);
  color: var(--theme-accent);
}
.sync-auto-downgrade-tag {
  padding: 1px 6px;
  border-radius: 999px;
  border: 1px solid var(--theme-danger);
  color: var(--theme-danger);
  font-size: 10.5px;
  font-weight: 600;
}
.sync-auto-hint {
  font-size: 11px;
  color: var(--theme-text-muted);
  line-height: 1.4;
}
.sync-auto-feedback {
  margin: 0;
  font-size: 11px;
  line-height: 1.4;
  color: var(--theme-danger);
  word-break: break-word;
}
.sync-auto-switch {
  position: relative;
  width: 34px;
  height: 18px;
  padding: 0;
  border-radius: 999px;
  border: 1px solid var(--theme-border);
  background: var(--theme-surface);
  cursor: pointer;
  flex-shrink: 0;
  transition: background-color 0.16s ease, border-color 0.16s ease;
}
.sync-auto-switch.is-checked {
  border-color: var(--theme-accent);
  background: var(--theme-accent);
}
.sync-auto-switch:disabled {
  cursor: not-allowed;
  opacity: 0.55;
}
.sync-auto-thumb {
  position: absolute;
  top: 2px;
  left: 2px;
  width: 12px;
  height: 12px;
  border-radius: 50%;
  background: var(--theme-text-secondary);
  transition: transform 0.16s ease, background-color 0.16s ease;
}
.sync-auto-switch.is-checked .sync-auto-thumb {
  transform: translateX(16px);
  background: var(--theme-accent-contrast);
}
</style>
