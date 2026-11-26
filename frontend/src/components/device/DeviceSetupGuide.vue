<template>
  <div class="device-empty-guide">
    <h3>尚未配对任何桌面端设备</h3>
    <p>安装 <code>labex-daemon</code> 后，只需两步即可把云端变更高速同步到本地目录：</p>
    <ol class="device-setup-steps">
      <li>
        <strong>第一步：生成配对码并注册本机</strong>
        <p>点击上方「添加设备」获取一次性配对码，并在本机终端运行：</p>
        <pre class="device-setup-cmd">{{ pairGuideCommand }}</pre>
      </li>
      <li>
        <strong>第二步：在网页确认并保持常驻在线</strong>
        <p>注册后设备会以「待确认」出现在这里，点击「确认添加」，然后在本机运行：</p>
        <pre class="device-setup-cmd">{{ DAEMON_RUN_COMMAND }}</pre>
      </li>
    </ol>
  </div>
</template>

<script setup>
// 唯一职责：没有设备时展示桌面端 daemon 的安装与配对两步引导。
import { computed } from 'vue'
import { DAEMON_RUN_COMMAND, buildDaemonPairCommand } from '@/constants/device'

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
