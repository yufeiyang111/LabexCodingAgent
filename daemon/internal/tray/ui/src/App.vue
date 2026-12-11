<script setup>
// 根组件：侧边栏 + 当前页面。
//
// 路由用 hash 而不是 history：页面由 http://127.0.0.1:<port>/ 提供，服务端只有
// 根路径，history 模式下刷新 /settings 会 404。
import { computed, onMounted, ref, watch } from 'vue'
import DashboardView from './views/DashboardView.vue'
import SettingsView from './views/SettingsView.vue'
import WorkbenchView from './views/WorkbenchView.vue'
import {
  initTheme,
  startPolling,
  stopPolling,
  toggleTheme,
  uiState,
} from './composables/useDesktopState.js'
import { consumeBootstrapOnce } from './composables/useSession.js'
import { enterShuttingDown } from './composables/useDesktopState.js'

const PAGES = [
  { id: 'dashboard', label: '看板' },
  { id: 'workbench', label: '工作台' },
  { id: 'settings', label: '设置' },
]

const current = ref(readPageFromHash())

function readPageFromHash() {
  const raw = (window.location.hash || '').replace(/^#\/?/, '').trim()
  return PAGES.some((p) => p.id === raw) ? raw : 'dashboard'
}

function goto(id) {
  current.value = id
  window.location.hash = id
}

window.addEventListener('hashchange', () => {
  current.value = readPageFromHash()
})

const connState = computed(() => {
  if (uiState.shuttingDown) return 'unknown'
  if (uiState.statusUnreachable) return 'error'
  return (uiState.snapshot && uiState.snapshot.connectionState) || 'connecting'
})

const connLabel = computed(() => {
  if (uiState.shuttingDown) return '正在退出后台服务'
  if (uiState.statusUnreachable) return '本地状态服务不可达'
  return (uiState.snapshot && uiState.snapshot.connectionLabel) || '加载中…'
})

// 页面隐藏时停轮询，重新可见时恢复：后台标签页不该继续拉本机状态。
function onVisibility() {
  if (document.hidden) {
    stopPolling()
  } else if (!uiState.shuttingDown) {
    startPolling()
  }
}

onMounted(() => {
  initTheme()
  consumeBootstrapOnce({ onServiceStopping: enterShuttingDown })
  startPolling()
  document.addEventListener('visibilitychange', onVisibility)
})

// 退出流程开始后不再恢复轮询。
watch(
  () => uiState.shuttingDown,
  (shuttingDown) => {
    if (shuttingDown) stopPolling()
  },
)
</script>

<template>
  <div class="workbench">
    <aside class="sidebar">
      <div class="sidebar-brand">
        <img class="sidebar-logo" src="./assets/labex-256.png" alt="" width="28" height="28" />
        <span class="sidebar-title">LabexAgent</span>
      </div>

      <nav class="sidebar-nav">
        <button
          v-for="page in PAGES"
          :key="page.id"
          type="button"
          class="sidebar-item"
          :class="{ 'is-active': current === page.id }"
          @click="goto(page.id)"
        >
          {{ page.label }}
        </button>
      </nav>

      <div class="sidebar-foot">
        <span class="status-pill" :class="'is-' + connState">
          <span class="status-dot" aria-hidden="true"></span>
          <span>{{ connLabel }}</span>
        </span>
        <button type="button" class="btn is-ghost" @click="toggleTheme">切换主题</button>
      </div>
    </aside>

    <main class="content">
      <DashboardView v-if="current === 'dashboard'" />
      <WorkbenchView v-else-if="current === 'workbench'" />
      <SettingsView v-else />
    </main>
  </div>
</template>
