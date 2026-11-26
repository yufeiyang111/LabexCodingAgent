<template>
  <section class="device-pair-card">
    <div class="device-pair-head">
      <div>
        <h2>添加桌面端设备</h2>
        <p>生成一次性配对码（5 分钟有效），在桌面端运行配对指令后回到本页确认添加。</p>
      </div>
      <button
        type="button"
        class="device-pair-action"
        :class="{ 'is-expired': expired }"
        :disabled="issuing"
        @click="emit('issue')"
      >
        {{ issuing ? '生成中…' : actionLabel }}
      </button>
    </div>

    <div v-if="error" class="device-pair-error" role="alert">{{ error }}</div>

    <div v-if="pairCode" class="device-pair-result" :class="{ 'is-expired': expired }">
      <div class="device-pair-code-row">
        <code class="device-pair-code" :class="{ 'is-expired': expired }">{{ pairCode }}</code>
        <button
          type="button"
          class="device-pair-copy"
          :disabled="!canCopy"
          @click="emit('copy')"
        >
          {{ copied ? '已复制' : '复制配对码' }}
        </button>
        <span class="device-pair-countdown" :class="{ 'is-expired': expired }">
          <template v-if="expired">配对码已过期，请点击「重新生成」</template>
          <template v-else>剩余有效期 {{ countdownText }}</template>
        </span>
      </div>

      <div class="device-pair-guide">
        <span class="device-pair-guide-label">在本地终端执行配对命令：</span>
        <pre class="device-pair-cmd">{{ pairCommand }}</pre>
        <p class="device-pair-next">
          命令执行成功后，设备会出现在下方列表「待确认」中，请点击「确认添加」完成配对。
        </p>
      </div>
    </div>
  </section>
</template>

<script setup>
// 唯一职责：展示桌面端配对引导、配对码大字号展示、有效期倒计时与复制控制。
import { computed } from 'vue'
import { buildDaemonPairCommand } from '@/constants/device'

const props = defineProps({
  pairCode: { type: String, default: '' },
  countdownText: { type: String, default: '' },
  expired: { type: Boolean, default: false },
  canCopy: { type: Boolean, default: false },
  actionLabel: { type: String, default: '添加设备' },
  issuing: { type: Boolean, default: false },
  copied: { type: Boolean, default: false },
  error: { type: String, default: '' },
  serverUrl: { type: String, default: '' }
})

const emit = defineEmits(['issue', 'copy'])

const pairCommand = computed(() => buildDaemonPairCommand(props.serverUrl, props.pairCode))
</script>

<style scoped>
.device-pair-card {
  display: flex;
  flex-direction: column;
  gap: 14px;
  padding: 18px 20px;
  border: 1px solid var(--theme-border);
  border-radius: var(--theme-radius);
  background: var(--theme-surface);
  color: var(--theme-text);
}
.device-pair-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 16px;
  flex-wrap: wrap;
}
.device-pair-head h2 {
  margin: 0;
  font-size: 16px;
  font-weight: 700;
  color: var(--theme-text);
}
.device-pair-head p {
  margin: 6px 0 0;
  font-size: 13px;
  line-height: 1.5;
  color: var(--theme-text-secondary);
}
.device-pair-action {
  padding: 9px 18px;
  border: 1px solid var(--theme-accent);
  border-radius: calc(var(--theme-radius) - 4px);
  background: var(--theme-accent);
  color: var(--theme-accent-contrast);
  font-size: 13px;
  font-weight: 600;
  font-family: inherit;
  cursor: pointer;
  white-space: nowrap;
}
.device-pair-action:hover:not(:disabled) {
  background: var(--theme-accent-strong);
  border-color: var(--theme-accent-strong);
}
.device-pair-action:disabled {
  opacity: 0.6;
  cursor: not-allowed;
}
.device-pair-error {
  padding: 9px 12px;
  border-radius: calc(var(--theme-radius) - 5px);
  border: 1px solid var(--theme-danger);
  background: color-mix(in srgb, var(--theme-danger) 10%, var(--theme-surface));
  color: var(--theme-danger);
  font-size: 12.5px;
}
.device-pair-result {
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding: 14px 16px;
  border-radius: calc(var(--theme-radius) - 3px);
  border: 1px solid var(--theme-border);
  background: var(--theme-surface-muted);
}
.device-pair-result.is-expired {
  border-color: var(--theme-danger);
}
.device-pair-code-row {
  display: flex;
  align-items: center;
  gap: 12px;
  flex-wrap: wrap;
}
.device-pair-code {
  padding: 8px 16px;
  border-radius: calc(var(--theme-radius) - 4px);
  border: 1px solid var(--theme-accent);
  background: var(--theme-accent-soft);
  color: var(--theme-accent);
  font-family: 'JetBrains Mono', monospace;
  font-size: 24px;
  font-weight: 700;
  letter-spacing: 0.14em;
  user-select: all;
}
.device-pair-code.is-expired {
  border-color: var(--theme-border);
  background: var(--theme-surface);
  color: var(--theme-text-muted);
  text-decoration: line-through;
}
.device-pair-copy {
  padding: 7px 14px;
  border: 1px solid var(--theme-border);
  border-radius: calc(var(--theme-radius) - 4px);
  background: var(--theme-surface);
  color: var(--theme-text);
  font-size: 12.5px;
  font-weight: 500;
  font-family: inherit;
  cursor: pointer;
}
.device-pair-copy:hover:not(:disabled) {
  border-color: var(--theme-accent);
  color: var(--theme-accent);
}
.device-pair-copy:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}
.device-pair-countdown {
  font-size: 12.5px;
  font-weight: 600;
  color: var(--theme-text-secondary);
  font-family: 'JetBrains Mono', monospace;
}
.device-pair-countdown.is-expired {
  color: var(--theme-danger);
  font-family: inherit;
}
.device-pair-guide {
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.device-pair-guide-label {
  font-size: 12px;
  color: var(--theme-text-secondary);
}
.device-pair-cmd {
  margin: 0;
  padding: 9px 12px;
  border-radius: calc(var(--theme-radius) - 5px);
  border: 1px solid var(--theme-border);
  background: var(--theme-surface);
  color: var(--theme-text);
  font-family: 'JetBrains Mono', monospace;
  font-size: 12px;
  overflow-x: auto;
}
.device-pair-next {
  margin: 0;
  font-size: 12px;
  color: var(--theme-text-muted);
}
</style>
