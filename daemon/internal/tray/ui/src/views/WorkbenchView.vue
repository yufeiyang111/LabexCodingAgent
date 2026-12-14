<script setup>
// 工作台：Side Bar（工作区切换 + 资源管理器/搜索 + 文件树）+ 编辑器区 + 浮层 + 状态栏插槽。
//
// 编辑器区（标签条 / 面包屑 / Monaco / 快速打开 / 空态）拆到 WorkbenchEditorPane.vue；
// 轮询只在工作台可见且窗口前台时进行；关窗口在 pagehide 刷脏文件，beforeunload 兜底（设计 §5.3）。
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import EditorStatusBar from '../components/EditorStatusBar.vue'
import ExplorerToolbar from '../components/ExplorerToolbar.vue'
import FileTree from '../components/FileTree.vue'
import SearchPanel from '../components/SearchPanel.vue'
import TabContextMenu from '../components/TabContextMenu.vue'
import TreeContextMenu from '../components/TreeContextMenu.vue'
import WorkbenchEditorPane from '../components/WorkbenchEditorPane.vue'
import WorkbenchSidebarHeader from '../components/WorkbenchSidebarHeader.vue'
import WorkbenchSidebarTabs from '../components/WorkbenchSidebarTabs.vue'
import { workspaceLabel } from '../composables/labels.js'
import { statusSlotEl } from '../composables/statusSlot.js'
import { activeTab, cycleIndent, openFile, pollActiveFile, reopenClosedTab, saveAllDirty, setTabLanguage, uiEditor } from '../composables/useEditor.js'
import { loadWorkspaces, openFolderDialog } from '../composables/useOpenFolder.js'
import { sessionUnavailableReason } from '../composables/useSession.js'
import { initSidebarPanel, PANEL_SEARCH, setSidebarPanel, sidebarPanel } from '../composables/useSidebarPanel.js'
import { useWorkbenchEmpty } from '../composables/useWorkbenchEmpty.js'
import { applySidebarWidth, commitSidebarWidth, initSidebarWidth, sidebarWidth } from '../composables/useSidebarWidth.js'
import { expandTo, refreshExpanded, toggleDir, uiWorkspace, visibleRows, WORKSPACE_POLL_MS } from '../composables/useWorkspace.js'
import { useQuickOpen } from '../composables/useQuickOpen.js'
import { useWorkbenchMenus } from '../composables/useWorkbenchMenus.js'
import { useWorkbenchShortcuts } from '../composables/useWorkbenchShortcuts.js'
import { cancelPendingSave, flushSave, readSession, restoreSession, scheduleSave } from '../composables/useWorkbenchSession.js'
import { useWorkspaceSelection } from '../composables/useWorkspaceSelection.js'
import { appHost, workbenchHost } from '../composables/workbenchBridge.js'

const { workspaceOptions, currentWorkspace, projectId, selectWorkspace, closeWorkspace, restoreWorkspace } =
  useWorkspaceSelection()
const readReason = computed(() => sessionUnavailableReason('workspace-read'))
const rootError = computed(() => {
  const node = uiWorkspace.nodes['']
  return (node && node.error) || uiWorkspace.error || ''
})
const emptyState = useWorkbenchEmpty({ readReason, workspaceOptions, currentWorkspace })
const activePath = computed(() => (activeTab.value ? activeTab.value.path : ''))
const rootPath = computed(() => (currentWorkspace.value ? currentWorkspace.value.path : ''))
const workspaceName = computed(() => workspaceLabel(currentWorkspace.value))

watch(readReason, (reason, prev) => {
  if (prev && !reason) restoreWorkspace()
})

watch(
  () => Boolean(uiWorkspace.nodes[''] && uiWorkspace.nodes[''].notFound),
  (notFound, prev) => {
    if (notFound && !prev) loadWorkspaces()
  },
)

let pollTimer = null
const runPoll = () => { refreshExpanded(); pollActiveFile() }
const startPoll = () => { if (pollTimer === null) pollTimer = setInterval(runPoll, WORKSPACE_POLL_MS) }
const stopPoll = () => { if (pollTimer !== null) { clearInterval(pollTimer); pollTimer = null } }
const onVisibility = () => { if (document.hidden) stopPoll(); else startPoll() }

// 关窗口时（设计 §5.3）优先在 pagehide 用正常请求刷脏文件与会话，beforeunload 仅作兜底。
const flushOnPageHide = () => {
  saveAllDirty()
  flushSave(() => projectId.value)
}

const flushOnBeforeUnload = () => {
  saveAllDirty({ unload: true })
  flushSave(() => projectId.value)
}

const markSessionDirty = () => scheduleSave(() => projectId.value)

watch(
  () => `${uiEditor.tabs.map((tab) => tab.path).join('\u0000')}|${uiEditor.activeId}`,
  markSessionDirty,
)
watch(() => Object.keys(uiWorkspace.expanded).join('\u0000'), markSessionDirty)

const sideEl = ref(null)
const searchRef = ref(null)
const resizing = ref(false)
const sidebarCollapsed = ref(false)
let stopDrag = null

const toggleSidebar = () => {
  sidebarCollapsed.value = !sidebarCollapsed.value
}

const switchSidebarPanel = (panel) => {
  setSidebarPanel(window.localStorage, panel)
}

const openSearchPanel = async () => {
  sidebarCollapsed.value = false
  switchSidebarPanel(PANEL_SEARCH)
  await nextTick()
  if (searchRef.value) searchRef.value.focusInput()
}

const onPickSearchMatch = (hit) => {
  openFile({
    projectId: projectId.value,
    path: hit.path,
    pendingPosition: { line: hit.line || 1, column: 1 },
  })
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

const { treeMenu, tabMenu, explorer, collapseAllDirs, moveInTree, onTreeContextMenu, onTabContextMenu } =
  useWorkbenchMenus({
    getProjectId: () => projectId.value,
    getRootPath: () => rootPath.value,
    getWorkspaceName: () => workspaceName.value,
    getFocusedRow: () => (treeRef.value ? treeRef.value.focusedRow() : null),
    getSelectedPaths: () => (treeRef.value ? treeRef.value.getSelectedPaths() : []),
    sideEl,
    onFocusPath: (path) => {
      if (treeRef.value) treeRef.value.revealPath(path)
    },
    onFocusEditor: () => (editorRef.value ? editorRef.value.focusEditor() : undefined),
  })

// ===== 快速打开 =====

const quickOpen = useQuickOpen({
  getRows: () => visibleRows.value,
  onPick: (row) => openFile({ projectId: projectId.value, path: row.path }),
})

const openQuickOpen = () => {
  if (appHost.value && appHost.value.closeCommandPalette) appHost.value.closeCommandPalette()
  quickOpen.open()
}

const createInExplorer = async (kind) => {
  if (emptyState.value) {
    openFolderDialog()
    return false
  }
  if (sidebarCollapsed.value) {
    sidebarCollapsed.value = false
    await nextTick()
  }
  return kind === 'folder' ? explorer.startNewFolder() : explorer.startNewFile()
}

// ===== 全局快捷键 =====

const onEscape = () => {
  if (treeMenu.state.open) {
    treeMenu.close()
    return true
  }
  if (tabMenu.state.open) {
    tabMenu.close()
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
  onSearch: openSearchPanel,
  onQuickOpen: openQuickOpen,
  onNewFile: () => createInExplorer('file'),
  onNewFolder: () => createInExplorer('folder'),
  onReopenTab: reopenClosedTab,
  onEscape,
})

// ===== 面包屑 / 状态栏 =====

const onReveal = async (path, isLast) => {
  await expandTo(path, { includeLast: !isLast })
  if (treeRef.value) treeRef.value.revealPath(path)
}

const editorRef = ref(null)
const statusBarRef = ref(null)

const onGotoLine = (line) => {
  if (editorRef.value) editorRef.value.revealLine(line)
}

const onCycleIndent = () => {
  const tab = activeTab.value
  if (tab) cycleIndent(tab.id)
}

const onChangeLanguage = (lang) => {
  const tab = activeTab.value
  if (tab) setTabLanguage(tab.id, lang)
}

const startGotoLine = () => {
  if (statusBarRef.value) statusBarRef.value.startEdit()
}

const indentLabel = computed(() => {
  const tab = activeTab.value
  if (!tab) return ''
  return editorRef.value ? editorRef.value.indentLabel() : ''
})

// ===== 会话恢复（上次打开的工作区 / 标签 / 光标 / 展开目录）=====

const restoreSessionOnce = async () => {
  await restoreWorkspace()
  const session = readSession(window.localStorage)
  if (!session) return
  await restoreSession(projectId.value, session)
}

// ===== 与外壳的接线 =====

workbenchHost.value = {
  toggleSidebar,
  openSearch: openSearchPanel,
  quickOpen: openQuickOpen,
  closeQuickOpen: () => quickOpen.close(),
  newFile: () => createInExplorer('file'),
  newFolder: () => createInExplorer('folder'),
  gotoLine: startGotoLine,
  closeWorkspace,
  selectWorkspace,
  reopenTab: reopenClosedTab,
}

onMounted(() => {
  initSidebarWidth(window.localStorage)
  initSidebarPanel(window.localStorage)
  document.addEventListener('visibilitychange', onVisibility)
  window.addEventListener('pagehide', flushOnPageHide)
  window.addEventListener('beforeunload', flushOnBeforeUnload)
  window.addEventListener('keydown', onShortcutKeydown)
  startPoll()
  restoreSessionOnce()
})

onBeforeUnmount(() => {
  workbenchHost.value = null
  if (stopDrag) stopDrag()
  cancelPendingSave()
  flushSave(() => projectId.value)
  document.removeEventListener('visibilitychange', onVisibility)
  window.removeEventListener('pagehide', flushOnPageHide)
  window.removeEventListener('beforeunload', flushOnBeforeUnload)
  window.removeEventListener('keydown', onShortcutKeydown)
  stopPoll()
})
</script>

<template>
  <div class="wb" :class="{ 'is-resizing': resizing }">
    <aside v-if="!sidebarCollapsed" ref="sideEl" class="vsc-sidebar" :style="{ width: `${sidebarWidth}px` }">
      <WorkbenchSidebarHeader :options="workspaceOptions" :project-id="projectId" @open="openFolderDialog" />
      <WorkbenchSidebarTabs :panel="sidebarPanel" @change="switchSidebarPanel" />
      <SearchPanel v-if="sidebarPanel === PANEL_SEARCH" ref="searchRef" :project-id="projectId" @pick="onPickSearchMatch" />
      <template v-else>
        <ExplorerToolbar
          v-if="!emptyState"
          @new-file="explorer.startNewFile"
          @new-folder="explorer.startNewFolder"
          @collapse-all="collapseAllDirs"
          @refresh="explorer.refresh"
        />
        <FileTree v-if="!emptyState" ref="treeRef" :active-path="activePath" @select="onSelect" @contextmenu="onTreeContextMenu" @move="moveInTree" />
        <div v-if="!emptyState && rootError" class="wb-side-note">{{ rootError }}</div>
      </template>
      <div class="vsc-sidebar-resizer" @mousedown="onResizerMouseDown"></div>
    </aside>

    <WorkbenchEditorPane
      ref="editorRef"
      :project-id="projectId"
      :empty-state="emptyState"
      :quick-open="quickOpen"
      @reveal="onReveal"
      @tab-contextmenu="onTabContextMenu"
      @open-folder="openFolderDialog"
      @cursor="markSessionDirty"
      @scroll="markSessionDirty"
    />

    <TreeContextMenu
      :state="treeMenu.state"
      @start="treeMenu.startMode"
      @cancel="treeMenu.cancel"
      @submit="treeMenu.submit"
      @copy="treeMenu.copyPath"
      @reveal="treeMenu.revealTarget"
      @collapse-all="collapseAllDirs"
      @close="treeMenu.close"
    />

    <TabContextMenu
      :state="tabMenu.state"
      :can-close-others="tabMenu.canCloseOthers()"
      :can-close-right="tabMenu.canCloseRight()"
      @close-tab="tabMenu.runClose"
      @close-others="tabMenu.runCloseOthers"
      @close-right="tabMenu.runCloseRight"
      @close-all="tabMenu.runCloseAll"
      @copy="tabMenu.copyPath"
      @reveal="tabMenu.reveal"
      @close="tabMenu.close"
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
        :language="activeTab ? activeTab.language : ''"
        @goto-line="onGotoLine"
        @cycle-indent="onCycleIndent"
        @change-language="onChangeLanguage"
      />
    </Teleport>
  </div>
</template>
