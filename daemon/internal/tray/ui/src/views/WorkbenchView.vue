<script setup>
// 工作台：Side Bar 文件树 + 编辑器区（标签条 + Monaco）。
//
// 轮询只在工作台可见时进行：页面切换会让本组件卸载（App.vue 用 v-if），
// 页面被切到后台（document.hidden）时也停。关窗口时在 pagehide 先用正常请求
// 刷一次脏文件，beforeunload 的 keepalive 请求只做兜底（设计 §5.3）。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import EditorStatusBar from '../components/EditorStatusBar.vue'
import EditorTabs from '../components/EditorTabs.vue'
import FileTree from '../components/FileTree.vue'
import MonacoHost from '../components/MonacoHost.vue'
import { statusSlotEl } from '../composables/statusSlot.js'
import { uiState } from '../composables/useDesktopState.js'
import {
  activateTab,
  activeTab,
  closeTab,
  openFile,
  pollActiveFile,
  saveActive,
  saveAllDirty,
  setCursor,
  uiEditor,
  updateContent,
} from '../composables/useEditor.js'
import { sessionUnavailableReason } from '../composables/useSession.js'
import {
  applySidebarWidth,
  commitSidebarWidth,
  initSidebarWidth,
  sidebarWidth,
} from '../composables/useSidebarWidth.js'
import {
  refreshExpanded,
  selectProject,
  toggleDir,
  uiWorkspace,
  WORKSPACE_POLL_MS,
} from '../composables/useWorkspace.js'

const bindings = computed(() =>
  uiState.snapshot && Array.isArray(uiState.snapshot.bindings) ? uiState.snapshot.bindings : [],
)
const projectId = ref(null)
const readReason = computed(() => sessionUnavailableReason('workspace-read'))
const rootError = computed(() => {
  const node = uiWorkspace.nodes['']
  return (node && node.error) || uiWorkspace.error || ''
})
const activePath = computed(() => (activeTab.value ? activeTab.value.path : ''))
const emptyText = computed(() => {
  if (readReason.value) return `工作台不可用：${readReason.value}`
  if (bindings.value.length === 0) {
    return '尚未绑定本地目录，工作台没有可显示的根目录。请先用 --bind 或 config.json 绑定目录。'
  }
  return '从左侧选择一个文件开始编辑。'
})

function chooseProject(id) {
  projectId.value = id
  selectProject(id)
}

// 状态快照每 2 秒刷新一次：只有在没选中项目、或选中的项目已不在绑定列表里时才重选，
// 否则会把已经展开的目录重置掉。
watch(
  bindings,
  (list) => {
    if (list.length === 0) {
      projectId.value = null
      return
    }
    if (projectId.value !== null && list.some((item) => item.projectId === projectId.value)) {
      return
    }
    chooseProject(list[0].projectId)
  },
  { immediate: true },
)

let pollTimer = null

const runPoll = () => {
  refreshExpanded()
  pollActiveFile()
}

const startPoll = () => {
  if (pollTimer !== null) return
  pollTimer = setInterval(runPoll, WORKSPACE_POLL_MS)
}

const stopPoll = () => {
  if (pollTimer === null) return
  clearInterval(pollTimer)
  pollTimer = null
}

const onVisibility = () => {
  if (document.hidden) {
    stopPoll()
  } else {
    startPoll()
  }
}

// 关窗口时把脏文件刷出去（设计 §5.3）。
//
// 实机验证（WebView2，WM_CLOSE 直接销毁窗口）：
//   - 编辑器失焦触发的 saveActive 是正常请求，会话 cookie 还在，实测 200；
//   - pagehide 里发正常请求同样带 cookie，实测 200；
//   - beforeunload 里发 keepalive 请求时序最靠后，cookie 可能已经没了，实测出现过 401。
// 所以先用 pagehide 正常请求刷一次，beforeunload 的 keepalive 只做兜底。
const flushOnPageHide = () => {
  saveAllDirty()
}

const flushOnBeforeUnload = () => {
  saveAllDirty({ unload: true })
}

// 拖拽 Side Bar 右边缘调宽：拖拽中只改运行时宽度，松手才写 localStorage。
const sideEl = ref(null)
const resizing = ref(false)
let stopDrag = null

const onResizerMouseDown = (event) => {
  if (event.button !== 0 || stopDrag) return
  event.preventDefault()
  const left = sideEl.value ? sideEl.value.getBoundingClientRect().left : 0
  const onMove = (moveEvent) => applySidebarWidth(moveEvent.clientX - left)
  const onUp = () => {
    stopDrag()
    commitSidebarWidth(window.localStorage)
  }
  stopDrag = () => {
    window.removeEventListener('mousemove', onMove)
    window.removeEventListener('mouseup', onUp)
    stopDrag = null
    resizing.value = false
  }
  resizing.value = true
  window.addEventListener('mousemove', onMove)
  window.addEventListener('mouseup', onUp)
}

onMounted(() => {
  initSidebarWidth(window.localStorage)
  document.addEventListener('visibilitychange', onVisibility)
  window.addEventListener('pagehide', flushOnPageHide)
  window.addEventListener('beforeunload', flushOnBeforeUnload)
  startPoll()
})

onBeforeUnmount(() => {
  if (stopDrag) stopDrag()
  document.removeEventListener('visibilitychange', onVisibility)
  window.removeEventListener('pagehide', flushOnPageHide)
  window.removeEventListener('beforeunload', flushOnBeforeUnload)
  stopPoll()
})

const onSelect = (row) => {
  if (row.isDir) {
    toggleDir(row.path)
    return
  }
  openFile({ projectId: projectId.value, path: row.path })
}

const onInput = (value) => {
  const tab = activeTab.value
  if (tab) updateContent(tab.id, value)
}

const onCursor = (line, column) => setCursor(line, column)

const onProjectChange = (event) => chooseProject(Number(event.target.value))
</script>

<template>
  <div class="wb" :class="{ 'is-resizing': resizing }">
    <aside ref="sideEl" class="vsc-sidebar" :style="{ width: `${sidebarWidth}px` }">
      <div class="vsc-sidebar-header">
        <select
          v-if="bindings.length > 1"
          class="vsc-sidebar-project"
          :value="projectId === null ? '' : projectId"
          @change="onProjectChange"
        >
          <option v-for="binding in bindings" :key="binding.projectId" :value="binding.projectId">
            {{ binding.projectId }} · {{ binding.localPath }}
          </option>
        </select>
        <span
          v-else-if="bindings.length === 1"
          class="vsc-sidebar-path mono"
          :title="bindings[0].localPath"
        >
          {{ bindings[0].localPath }}
        </span>
        <span v-else>工作台</span>
      </div>

      <FileTree :active-path="activePath" @select="onSelect" />
      <div v-if="rootError" class="wb-side-note">{{ rootError }}</div>
      <div class="vsc-sidebar-resizer" @mousedown="onResizerMouseDown"></div>
    </aside>

    <section class="wb-main">
      <EditorTabs
        :tabs="uiEditor.tabs"
        :active-id="uiEditor.activeId"
        @activate="activateTab"
        @close="closeTab"
      />
      <div v-if="uiEditor.error" class="wb-alert">{{ uiEditor.error }}</div>
      <MonacoHost
        v-if="activeTab"
        :model-value="activeTab.content"
        :language="activeTab.language"
        @update:model-value="onInput"
        @cursor="onCursor"
        @save="saveActive"
        @blur="saveActive"
      />
      <div v-else class="wb-empty">{{ emptyText }}</div>
    </section>

    <Teleport v-if="statusSlotEl" :to="statusSlotEl">
      <EditorStatusBar
        :cursor="uiEditor.cursor"
        :size="activeTab ? activeTab.size : 0"
        :dirty="Boolean(activeTab && activeTab.dirty)"
        :save-error="Boolean(activeTab && activeTab.saveError)"
        :large-file="Boolean(activeTab && activeTab.largeFile)"
        :message="uiEditor.statusMessage"
      />
    </Teleport>
  </div>
</template>
