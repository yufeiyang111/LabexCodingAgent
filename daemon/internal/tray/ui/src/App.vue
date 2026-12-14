<script setup>
// 根组件：Activity Bar + 页面区 + 通栏 Status Bar（VS Code 三段式）。
//
// 路由用 hash 而不是 history：页面由 http://127.0.0.1:<port>/ 提供，服务端只有
// 根路径，history 模式下刷新 /settings 会 404。
//
// 只有一层导航：Activity Bar 的三个图标就是三个页面。文件树属于工作台页自己的
// Side Bar，不在导航里再套一层；看板与设置页没有 Side Bar，内容直接铺在页面区。
//
// Activity Bar 默认「图标 + 文字标题」，右下角开关折叠成只有图标的窄条。
// 展开态右边缘可拖拽调宽；折叠态宽度固定（窄条只有图标，再宽也没内容）。
// 宽度由 CSS 过渡，标签用 max-width + opacity 收起，不做 display 切换（那样没有动画）。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import AboutPanel from './components/AboutPanel.vue'
import AccountModal from './components/AccountModal.vue'
import AppIcon from './components/icons/AppIcon.vue'
import CommandPalette from './components/CommandPalette.vue'
import ConfirmDialog from './components/ConfirmDialog.vue'
import MenuBar from './components/MenuBar.vue'
import OpenFolderDialog from './components/OpenFolderDialog.vue'
import DashboardView from './views/DashboardView.vue'
import SettingsView from './views/SettingsView.vue'
import WorkbenchView from './views/WorkbenchView.vue'
import { statusSlotEl } from './composables/statusSlot.js'
import {
  activityBarExpanded,
  activityBarWidth,
  applyActivityBarWidth,
  commitActivityBarWidth,
  currentActivityBarWidth,
  initActivityBar,
  toggleActivityBar,
} from './composables/useActivityBar.js'
import {
  initTheme,
  startPolling,
  stopPolling,
  toggleTheme,
  uiState,
} from './composables/useDesktopState.js'
import { useCommandPalette } from './composables/useCommandPalette.js'
import { saveAllDirty } from './composables/useEditor.js'
import { initEditorPrefs } from './composables/useEditorPrefs.js'
import { runMenuAction } from './composables/useMenuActions.js'
import {
  accountAvatarUrl,
  accountInitial,
  loadAccountState,
  openAccountModal,
  uiAccount,
} from './composables/useAccount.js'
import { consumeBootstrapOnce, sessionUnavailableReason, uiSession } from './composables/useSession.js'
import { enterShuttingDown } from './composables/useDesktopState.js'
import { initZoom } from './composables/uiZoom.js'
import { appHost, workbenchHost } from './composables/workbenchBridge.js'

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

const barEl = ref(null)

// 折叠开关的落盘必须在脚本里做：Vue 模板表达式只允许白名单里的全局对象，
// 模板里写 window.localStorage 会被编译成 _ctx.window，点击时直接抛错。
const onToggleActivityBar = () => toggleActivityBar(window.localStorage)

const menuBarRef = ref(null)
const palette = useCommandPalette({
  onBeforeOpen: () => {
    if (menuBarRef.value) menuBarRef.value.close()
    const wb = workbenchHost.value
    if (wb && typeof wb.closeQuickOpen === 'function') wb.closeQuickOpen()
  },
  getExtraCommands: () => [
    {
      id: 'app.toggleActivityBar',
      label: '折叠 / 展开侧边栏',
      group: '界面',
      accelerator: '',
      run: onToggleActivityBar,
    },
    { id: 'nav.dashboard', label: '转到看板', group: '界面', accelerator: '', run: () => goto('dashboard') },
    { id: 'nav.workbench', label: '转到工作台', group: '界面', accelerator: '', run: () => goto('workbench') },
    { id: 'nav.settings', label: '转到设置', group: '界面', accelerator: '', run: () => goto('settings') },
  ],
})

const onGlobalKeydown = (event) => {
  if (palette.state.open && event.key === 'Escape') {
    event.preventDefault()
    event.stopPropagation()
    palette.close()
    return
  }
  if (!(event.ctrlKey || event.metaKey) || event.altKey) return
  const key = String(event.key || '').toLowerCase()
  if (event.shiftKey && key === 'p') {
    event.preventDefault()
    event.stopPropagation()
    palette.toggle()
  } else if (event.shiftKey && key === 's') {
    event.preventDefault()
    event.stopPropagation()
    saveAllDirty()
  } else if (event.shiftKey && key === 'f') {
    event.preventDefault()
    event.stopPropagation()
    runMenuAction('view.search')
  }
}

// ===== Activity Bar 宽度拖拽 =====
//
// 拖拽中只改运行时宽度，松手才落盘。折叠态不参与拖拽（窄条宽度固定）。
const resizingBar = ref(false)
let stopBarDrag = null

const onBarResizerMouseDown = (event) => {
  if (event.button !== 0 || stopBarDrag || !activityBarExpanded.value) return
  event.preventDefault()
  const left = barEl.value ? barEl.value.getBoundingClientRect().left : 0
  const onMove = (moveEvent) => applyActivityBarWidth(moveEvent.clientX - left)
  const onUp = () => {
    stopBarDrag()
    commitActivityBarWidth(window.localStorage)
  }
  stopBarDrag = () => {
    window.removeEventListener('mousemove', onMove)
    window.removeEventListener('mouseup', onUp)
    stopBarDrag = null
    resizingBar.value = false
  }
  resizingBar.value = true
  window.addEventListener('mousemove', onMove)
  window.addEventListener('mouseup', onUp)
}

const barWidth = computed(() => currentActivityBarWidth(activityBarExpanded.value, activityBarWidth.value))

const accountButtonTitle = computed(() =>
  uiAccount.loggedIn
    ? `账户：${uiAccount.displayName || uiAccount.username}`
    : '账户：点击登录或注册',
)
const accountButtonLabel = computed(() =>
  uiAccount.loggedIn ? (uiAccount.displayName || uiAccount.username) : '账户 · 未登录',
)
const onOpenAccount = () => openAccountModal(uiAccount.loggedIn ? 'details' : 'login')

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
  initActivityBar(window.localStorage)
  initEditorPrefs(window.localStorage)
  consumeBootstrapOnce({ onServiceStopping: enterShuttingDown })
  startPolling()
  document.addEventListener('visibilitychange', onVisibility)
  window.addEventListener('keydown', onGlobalKeydown, true)
  appHost.value = {
    gotoPage: goto,
    openCommandPalette: palette.open,
    closeCommandPalette: palette.close,
    openAccountModal,
  }
})

onBeforeUnmount(() => {
  if (stopBarDrag) stopBarDrag()
  window.removeEventListener('keydown', onGlobalKeydown, true)
  appHost.value = null
})

// 退出流程开始后不再恢复轮询。
watch(
  () => uiState.shuttingDown,
  (shuttingDown) => {
    if (shuttingDown) stopPolling()
  },
)

// 本机窗口会话就绪后立刻拉取一次云端账号摘要，看板即可展示实时引导。
watch(
  () => uiSession.mode,
  (mode) => {
    if (mode === 'ready' && !sessionUnavailableReason('settings')) loadAccountState()
  },
  { immediate: true },
)
</script>

<template>
  <div
    class="vsc-app"
    :class="{ 'is-rail': !activityBarExpanded, 'is-resizing-bar': resizingBar }"
    :style="{ '--vsc-activitybar-current': `${barWidth}px` }"
  >
    <MenuBar ref="menuBarRef" />

    <nav
      ref="barEl"
      class="vsc-activitybar"
      :class="{ 'is-rail': !activityBarExpanded }"
      aria-label="页面导航"
    >
      <button
        v-for="page in PAGES"
        :key="page.id"
        type="button"
        class="vsc-activity-item"
        :class="{ 'is-active': current === page.id }"
        :title="page.label"
        :aria-label="page.label"
        :aria-current="current === page.id ? 'page' : undefined"
        @click="goto(page.id)"
      >
        <AppIcon :name="page.icon" />
        <span class="vsc-activity-label">{{ page.label }}</span>
      </button>

      <button
        type="button"
        class="vsc-activity-item vsc-activity-account"
        :title="accountButtonTitle"
        :aria-label="accountButtonTitle"
        @click="onOpenAccount"
      >
        <img
          v-if="accountAvatarUrl && uiAccount.loggedIn"
          class="vsc-activity-avatar"
          :src="accountAvatarUrl"
          alt="账户头像"
        />
        <span v-else-if="uiAccount.loggedIn" class="vsc-activity-avatar-badge">{{ accountInitial || 'U' }}</span>
        <AppIcon v-else name="user" />
        <span class="vsc-activity-label">{{ accountButtonLabel }}</span>
      </button>

      <button
        type="button"
        class="vsc-activity-item vsc-activity-toggle"
        :title="activityBarExpanded ? '折叠侧边栏' : '展开侧边栏'"
        :aria-label="activityBarExpanded ? '折叠侧边栏' : '展开侧边栏'"
        :aria-expanded="activityBarExpanded"
        @click="onToggleActivityBar"
      >
        <AppIcon :name="activityBarExpanded ? 'sidebarCollapse' : 'sidebarExpand'" />
        <span class="vsc-activity-label">{{ activityBarExpanded ? '折叠' : '展开' }}</span>
      </button>

      <!-- 拖拽右边缘调宽：只在展开态出现，命中区跨在边框两侧。 -->
      <div
        v-if="activityBarExpanded"
        class="vsc-activitybar-resizer"
        role="separator"
        aria-orientation="vertical"
        aria-label="调整侧边栏宽度"
        @mousedown="onBarResizerMouseDown"
      ></div>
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
    <ConfirmDialog />
    <CommandPalette :palette="palette" />
    <AccountModal />
  </div>
</template>
