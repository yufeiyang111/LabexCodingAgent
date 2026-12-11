<script setup>
// 根组件：Activity Bar + 页面区 + 通栏 Status Bar（VS Code 三段式）。
//
// 路由用 hash 而不是 history：页面由 http://127.0.0.1:<port>/ 提供，服务端只有
// 根路径，history 模式下刷新 /settings 会 404。
//
// 只有一层导航：Activity Bar 的三个图标就是三个页面。文件树属于工作台页自己的
// Side Bar，不在导航里再套一层；看板与设置页没有 Side Bar，内容直接铺在页面区。
import { computed, onMounted, ref, watch } from 'vue'
import AboutPanel from './components/AboutPanel.vue'
import AppIcon from './components/icons/AppIcon.vue'
import MenuBar from './components/MenuBar.vue'
import OpenFolderDialog from './components/OpenFolderDialog.vue'
import DashboardView from './views/DashboardView.vue'
import SettingsView from './views/SettingsView.vue'
import WorkbenchView from './views/WorkbenchView.vue'
import { statusSlotEl } from './composables/statusSlot.js'
import {
  initTheme,
  startPolling,
  stopPolling,
  toggleTheme,
  uiState,
} from './composables/useDesktopState.js'
import { consumeBootstrapOnce } from './composables/useSession.js'
import { enterShuttingDown } from './composables/useDesktopState.js'
import { initZoom } from './composables/uiZoom.js'

const PAGES = [
  { id: 'dashboard', label: '看板', icon: 'dashboard' },
  { id: 'workbench', label: '工作台', icon: 'workbench' },
  { id: 'settings', label: '设置', icon: 'settings' },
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

// 状态栏右侧的页面信息：工作台页放的是编辑器状态项（由 WorkbenchView Teleport 进来），
// 看板与设置页各放一句与本页相关的摘要。
const pageInfo = computed(() => {
  const snap = uiState.snapshot
  if (current.value === 'dashboard') {
    if (!snap) return '加载中…'
    const count = Array.isArray(snap.bindings) ? snap.bindings.length : 0
    return `已绑定 ${count} 个目录 · 待处理 ${snap.pendingCount || 0}`
  }
  if (current.value === 'settings') {
    return (snap && snap.stateDir) || '状态目录未知'
  }
  return ''
})

// 状态栏右侧插槽的宿主元素：工作台页把 EditorStatusBar Teleport 进来。
const setStatusSlot = (el) => {
  statusSlotEl.value = el
}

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
  initZoom()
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
  <div class="vsc-app">
    <MenuBar />

    <nav class="vsc-activitybar" aria-label="页面导航">
      <button
        v-for="page in PAGES"
        :key="page.id"
        type="button"
        class="vsc-activity-item"
        :class="{ 'is-active': current === page.id }"
        :title="page.label"
        :aria-label="page.label"
        @click="goto(page.id)"
      >
        <AppIcon :name="page.icon" />
      </button>
    </nav>

    <div class="vsc-body">
      <div v-if="current === 'dashboard'" class="vsc-page">
        <DashboardView />
      </div>
      <WorkbenchView v-else-if="current === 'workbench'" />
      <div v-else class="vsc-page">
        <SettingsView />
      </div>
    </div>

    <footer class="vsc-statusbar">
      <div class="vsc-statusbar-left">
        <span class="status-pill" :class="'is-' + connState">
          <span class="status-dot" aria-hidden="true"></span>
          <span>{{ connLabel }}</span>
        </span>
      </div>
      <div class="vsc-statusbar-right">
        <div class="vsc-statusbar-slot" :ref="setStatusSlot">
          <span v-if="current !== 'workbench'" class="vsc-status-item">{{ pageInfo }}</span>
        </div>
        <button
          type="button"
          class="vsc-status-item vsc-status-button"
          title="在深色与浅色之间切换"
          @click="toggleTheme"
        >
          切换主题
        </button>
      </div>
    </footer>

    <OpenFolderDialog />
    <AboutPanel />
  </div>
</template>
