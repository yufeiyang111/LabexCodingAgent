<template>
  <div class="device-empty-guide">
    <h3>{{ DAEMON_GUIDE_HEADER.title }}</h3>
    <p>{{ DAEMON_GUIDE_HEADER.subtitle }}</p>
    <ol class="device-setup-steps">
      <li>
        <strong>{{ DAEMON_GUIDE_DOWNLOAD.title }}</strong>
        <p>{{ DAEMON_GUIDE_DOWNLOAD.description }}</p>
        <a
          class="device-download-link"
          :href="DAEMON_GUIDE_DOWNLOAD.url"
          target="_blank"
          rel="noopener noreferrer"
        >
          {{ DAEMON_GUIDE_DOWNLOAD.linkLabel }}
        </a>
      </li>
      <li>
        <strong>{{ DAEMON_GUIDE_PAIR.title }}</strong>
        <p>{{ DAEMON_GUIDE_PAIR.description }}</p>
        <pre class="device-setup-cmd">{{ pairGuideCommand }}</pre>
      </li>
      <li>
        <strong>{{ DAEMON_GUIDE_RUN.title }}</strong>
        <p>{{ DAEMON_GUIDE_RUN.description }}</p>
        <pre class="device-setup-cmd">{{ DAEMON_RUN_COMMAND }}</pre>
      </li>
    </ol>
  </div>
</template>

<script setup>
// 唯一职责：没有设备时展示桌面端 daemon 下载、配对与运行的三步引导（文案统一来自 constants/device）。
import { computed } from 'vue'
import {
  DAEMON_GUIDE_DOWNLOAD,
  DAEMON_GUIDE_HEADER,
  DAEMON_GUIDE_PAIR,
  DAEMON_GUIDE_RUN,
  DAEMON_RUN_COMMAND,
  buildDaemonPairCommand
} from '@/constants/device'

const props = defineProps({
  serverUrl: { type: String, default: '' }
})

const pairGuideCommand = computed(() => buildDaemonPairCommand(props.serverUrl, '<配对码>'))
</script>

<style scoped>
.device-empty-guide {
  padding: 18px;
  border-radius: calc(var(--theme-radius) - 3px);
  border: 1px dashed var(--theme-border);
  background: var(--theme-surface-muted);
}
.device-empty-guide h3 {
  margin: 0 0 6px;
  font-size: 15px;
  color: var(--theme-text);
}
.device-empty-guide > p {
  margin: 0 0 12px;
  font-size: 13px;
  color: var(--theme-text-secondary);
}
.device-setup-steps {
  margin: 0;
  padding-left: 18px;
  display: flex;
  flex-direction: column;
  gap: 12px;
  font-size: 13px;
  color: var(--theme-text);
}
.device-setup-steps p {
  margin: 4px 0 6px;
  font-size: 12.5px;
  color: var(--theme-text-secondary);
}
.device-download-link {
  display: inline-flex;
  align-items: center;
  padding: 5px 12px;
  border-radius: calc(var(--theme-radius) - 5px);
  border: 1px solid var(--theme-accent);
  background: var(--theme-accent-soft);
  color: var(--theme-accent);
  font-size: 12.5px;
  font-weight: 600;
  text-decoration: none;
}
.device-download-link:hover {
  background: var(--theme-accent);
  color: var(--theme-accent-contrast);
}
.device-setup-cmd {
  margin: 0;
  padding: 8px 12px;
  border-radius: calc(var(--theme-radius) - 5px);
  border: 1px solid var(--theme-border);
  background: var(--theme-surface);
  color: var(--theme-text);
  font-family: 'JetBrains Mono', monospace;
  font-size: 12px;
  overflow-x: auto;
}
</style>
