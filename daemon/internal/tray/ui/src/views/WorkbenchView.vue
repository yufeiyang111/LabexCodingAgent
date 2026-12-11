<script setup>
// 工作台：Side Bar 文件树 + 编辑器区（标签条 + 面包屑 + Monaco）。
//
// 轮询只在工作台可见时进行：页面切换会让本组件卸载（App.vue 用 v-if），
// 页面被切到后台（document.hidden）时也停。关窗口时在 pagehide 先用正常请求
// 刷一次脏文件，beforeunload 的 keepalive 请求只做兜底（设计 §5.3）。
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import EditorStatusBar from '../components/EditorStatusBar.vue'
import EditorTabs from '../components/EditorTabs.vue'
import FileTree from '../components/FileTree.vue'
import FileIcon from '../components/icons/FileIcon.vue'
import MonacoHost from '../components/MonacoHost.vue'
import QuickOpenPanel from '../components/QuickOpenPanel.vue'
import TreeContextMenu from '../components/TreeContextMenu.vue'
import WorkbenchSidebarHeader from '../components/WorkbenchSidebarHeader.vue'
import WorkspaceBreadcrumbs from '../components/WorkspaceBreadcrumbs.vue'
import { statusSlotEl } from '../composables/statusSlot.js'
import {
  activateTab,
  activeTab,
  closeTab,
  closeTabsUnder,
  cycleIndent,
  INDENT_MODES,
  openFile,
  pollActiveFile,
  retargetTabs,
  saveActive,
  saveAllDirty,
  setCursor,
  setStatusMessage,
  uiEditor,
  updateContent,
} from '../composables/useEditor.js'
import { openFolderDialog } from '../composables/useOpenFolder.js'
import { sessionUnavailableReason } from '../composables/useSession.js'
import {
  applySidebarWidth,
  commitSidebarWidth,
  initSidebarWidth,
  sidebarWidth,
} from '../composables/useSidebarWidth.js'
import {
  dropNode,
  expandTo,
  refreshExpanded,
  renameNode,
  toggleDir,
  uiWorkspace,
  visibleRows,
  WORKSPACE_POLL_MS,
} from '../composables/useWorkspace.js'
import { useQuickOpen } from '../composables/useQuickOpen.js'
import { useTreeContextMenu } from '../composables/useTreeContextMenu.js'
import { useWorkbenchShortcuts } from '../composables/useWorkbenchShortcuts.js'
import { useWorkspaceSelection } from '../composables/useWorkspaceSelection.js'
import { workbenchHost } from '../composables/workbenchBridge.js'

// 工作区选择（候选列表、切换、关闭、恢复上次打开）在 useWorkspaceSelection.js。
const { workspaceOptions, projectId, chooseProject, selectWorkspace, closeWorkspace, restoreWorkspace } =
  useWorkspaceSelection()
const readReason = computed(() => sessionUnavailableReason('workspace-read'))
const rootError = computed(() => {
  const node = uiWorkspace.nodes['']
  return (node && node.error) || uiWorkspace.error || ''
})
const activePath = computed(() => (activeTab.value ? activeTab.value.path : ''))
const openTabUids = computed(() => uiEditor.tabs.map((tab) => tab.uid))
const indentLabel = computed(() => {
  const tab = activeTab.value
  if (!tab) return ''
  const mode = INDENT_MODES.find(
    (item) => item.tabSize === tab.tabSize && item.insertSpaces === tab.insertSpaces,
  )
  return mode ? mode.label : ''
})
// 正常情况返回空串，由模板渲染图标 + 两行文案；不可用时返回原因。
const emptyText = computed(() => {
  if (readReason.value) return `工作台不可用：${readReason.value}`
  if (workspaceOptions.value.length === 0) {
    return '尚未绑定本地目录，工作台没有可显示的根目录。请用「文件 → 打开文件夹…」选一个目录。'
  }
  return ''
})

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
const sidebarCollapsed = ref(false)
let stopDrag = null

const toggleSidebar = () => {
  sidebarCollapsed.value = !sidebarCollapsed.value
}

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

// ===== 文件树 =====

const treeRef = ref(null)

const onSelect = (row) => {
  if (row.isDir) {
    toggleDir(row.path)
    return
  }
  openFile({ projectId: projectId.value, path: row.path })
}

const menu = useTreeContextMenu({
  getProjectId: () => projectId.value,
  onRenamed: (from, to) => {
    renameNode(from, to)
    retargetTabs(from, to)
    refreshExpanded()
    setStatusMessage(`已重命名为 ${to}`)
  },
  onDeleted: (path) => {
    dropNode(path)
    closeTabsUnder(path)
    refreshExpanded()
    setStatusMessage(`已删除 ${path}`)
  },
  onCreated: async (path, isDir) => {
    refreshExpanded()
    // 只有新建文件才打开：新建文件夹去打开它会得到后端的「path 不是文件」。
    if (!isDir) await openFile({ projectId: projectId.value, path })
    // openFile 成功会清掉 statusMessage，所以提示必须等它结束再写。
    setStatusMessage(isDir ? `已创建文件夹 ${path}` : `已创建 ${path}`)
  },
  onCopied: (text) => setStatusMessage(`已复制相对路径：${text}`),
})

const onRowContextMenu = (event, row) => menu.openAt(event, row)

// ===== 快速打开 =====

const quickOpen = useQuickOpen({
  getRows: () => visibleRows.value,
  onPick: (row) => openFile({ projectId: projectId.value, path: row.path }),
})

// ===== 全局快捷键 =====

const onEscape = () => {
  if (menu.state.open) {
    menu.close()
    return true
  }
  if (quickOpen.state.open) {
    quickOpen.close()
    return true
  }
  const focused = document.activeElement
  if (focused && focused.closest && focused.closest('.wb-editor')) {
    if (treeRef.value) treeRef.value.focusTree()
    return true
  }
  return false
}

const { onKeydown: onShortcutKeydown } = useWorkbenchShortcuts({
  onToggleSidebar: toggleSidebar,
  onQuickOpen: () => quickOpen.open(),
  onEscape,
})

// ===== 面包屑 / 状态栏 =====

const onReveal = async (path, isLast) => {
  await expandTo(path, { includeLast: !isLast })
  if (treeRef.value) treeRef.value.revealPath(path)
}

const monacoRef = ref(null)

const onGotoLine = (line) => {
  if (monacoRef.value) monacoRef.value.revealLine(line)
}

const onCycleIndent = () => {
  if (activeTab.value) cycleIndent(activeTab.value.id)
}

const onInput = (value) => {
  const tab = activeTab.value
  if (tab) updateContent(tab.id, value)
}

const onCursor = (line, column) => setCursor(line, column)

const onProjectChange = (id) => chooseProject(id)

// ===== 与外壳的接线（菜单栏、打开文件夹对话框）=====

const statusBarRef = ref(null)

// 「转到 → 转到行…」复用状态栏那个行号输入。
const startGotoLine = () => {
  if (statusBarRef.value) statusBarRef.value.startEdit()
}

workbenchHost.value = {
  toggleSidebar,
  quickOpen: () => quickOpen.open(),
  gotoLine: startGotoLine,
  closeWorkspace,
  selectWorkspace,
}

onMounted(() => {
  initSidebarWidth(window.localStorage)
  document.addEventListener('visibilitychange', onVisibility)
  window.addEventListener('pagehide', flushOnPageHide)
  window.addEventListener('beforeunload', flushOnBeforeUnload)
  window.addEventListener('keydown', onShortcutKeydown)
  startPoll()
  restoreWorkspace()
})

onBeforeUnmount(() => {
  workbenchHost.value = null
  if (stopDrag) stopDrag()
  document.removeEventListener('visibilitychange', onVisibility)
  window.removeEventListener('pagehide', flushOnPageHide)
  window.removeEventListener('beforeunload', flushOnBeforeUnload)
  window.removeEventListener('keydown', onShortcutKeydown)
  stopPoll()
})
</script>

<template>
  <div class="wb" :class="{ 'is-resizing': resizing }">
    <aside
      v-if="!sidebarCollapsed"
      ref="sideEl"
      class="vsc-sidebar"
      :style="{ width: `${sidebarWidth}px` }"
    >
      <WorkbenchSidebarHeader
        :options="workspaceOptions"
        :project-id="projectId"
        @change="onProjectChange"
        @open="openFolderDialog"
      />
      <FileTree ref="treeRef" :active-path="activePath" @select="onSelect" @contextmenu="onRowContextMenu" />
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
      <WorkspaceBreadcrumbs v-if="activeTab" :path="activeTab.path" @reveal="onReveal" />
      <div v-if="uiEditor.error" class="wb-alert">{{ uiEditor.error }}</div>
      <div class="wb-editor-area">
        <MonacoHost
          v-if="activeTab"
          ref="monacoRef"
          :tab-id="activeTab.uid"
          :model-value="activeTab.content"
          :language="activeTab.language"
          :open-tab-ids="openTabUids"
          :tab-size="activeTab.tabSize"
          :insert-spaces="activeTab.insertSpaces"
          @update:model-value="onInput"
          @cursor="onCursor"
          @save="saveActive"
          @blur="saveActive"
        />
        <div v-else class="wb-empty">
          <template v-if="emptyText">{{ emptyText }}</template>
          <template v-else>
            <FileIcon path="untitled.txt" />
            <div class="wb-empty-title">尚未打开文件</div>
            <div class="wb-empty-hint">Ctrl+P 快速打开 · 从左侧资源管理器选择文件</div>
          </template>
        </div>
        <div v-if="uiEditor.loading" class="wb-editor-loading">正在打开文件…</div>
        <QuickOpenPanel
          :open="quickOpen.state.open"
          :query="quickOpen.state.query"
          :results="quickOpen.results.value"
          :index="quickOpen.state.index"
          @input="quickOpen.setQuery"
          @pick="quickOpen.pick"
          @keydown="quickOpen.onKeydown"
        />
      </div>
    </section>

    <TreeContextMenu
      :state="menu.state"
      @start="menu.startMode"
      @cancel="menu.cancel"
      @submit="menu.submit"
      @copy="menu.copyRelativePath"
      @close="menu.close"
    />

    <Teleport v-if="statusSlotEl" :to="statusSlotEl">
      <EditorStatusBar
        ref="statusBarRef"
        :cursor="uiEditor.cursor"
        :size="activeTab ? activeTab.size : 0"
        :dirty="Boolean(activeTab && activeTab.dirty)"
        :save-error="Boolean(activeTab && activeTab.saveError)"
        :large-file="Boolean(activeTab && activeTab.largeFile)"
        :message="uiEditor.statusMessage"
        :indent-label="indentLabel"
        @goto-line="onGotoLine"
        @cycle-indent="onCycleIndent"
      />
    </Teleport>
  </div>
</template>
