<script setup>
// Side Bar 头部工作区切换按钮 + 内嵌下拉面板。
//
// 0 个工作区时按钮不可展开、显示「工作台」，点击直接打开管理对话框；
// 有工作区时显示图标 + workspaceLabel(entry) + ▾，点击展开 WorkspacePicker。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import WorkspaceKindIcon from './icons/WorkspaceKindIcon.vue'
import WorkspacePicker from './WorkspacePicker.vue'
import { workspaceLabel } from '../composables/labels.js'
import { uiAccount } from '../composables/useAccount.js'
import { loadCloudProjects } from '../composables/useCloudProjects.js'
import {
  currentKey,
  loadWorkspaces,
  selectWorkspace,
  uiOpenFolder,
} from '../composables/useOpenFolder.js'
import { useWorkspacePicker } from '../composables/useWorkspacePicker.js'

const props = defineProps({
  options: { type: Array, default: () => [] },
  projectId: { type: Number, default: null },
})

const emit = defineEmits(['open'])

const btnRef = ref(null)

const currentEntry = computed(
  () => props.options.find((item) => item.id === props.projectId) || null,
)
const currentMissing = computed(
  () => Boolean(currentEntry.value && currentEntry.value.exists === false),
)
const headerLabel = computed(() =>
  currentEntry.value ? workspaceLabel(currentEntry.value) : '工作台',
)
const headerKind = computed(() => (currentEntry.value ? currentEntry.value.kind : 'local'))
const headerTitle = computed(() =>
  currentEntry.value ? currentEntry.value.path : '打开文件夹',
)

const picker = useWorkspacePicker({
  getCloud: () => uiOpenFolder.cloud,
  getLocal: () => uiOpenFolder.local,
  getOptions: () => props.options,
  isLoaded: () => uiOpenFolder.loaded,
  hasExtraSection: () => Boolean(uiAccount.loggedIn),
  onSelectWorkspace: (id, kind) => selectWorkspace(id, kind),
  onLoadWorkspaces: () => {
    loadWorkspaces()
    if (uiAccount.loggedIn) loadCloudProjects()
  },
  onOpenDialog: (opts) => emit('open', opts),
})

const hasWorkspaces = picker.hasWorkspaces

const onWindowKeydown = (event) => {
  if (picker.state.open && event.key === 'Escape') {
    event.preventDefault()
    event.stopPropagation()
    picker.close()
    if (btnRef.value) btnRef.value.focus()
  }
}

watch(
  () => uiOpenFolder.open,
  (isOpen) => {
    if (isOpen) picker.close()
  },
)

onMounted(() => {
  document.addEventListener('mousedown', picker.onDocumentMouseDown)
  window.addEventListener('keydown', onWindowKeydown, true)
  if (uiAccount.loggedIn) loadCloudProjects()
})

onBeforeUnmount(() => {
  document.removeEventListener('mousedown', picker.onDocumentMouseDown)
  window.removeEventListener('keydown', onWindowKeydown, true)
})
</script>

<template>
  <div class="vsc-sidebar-header">
    <button
      ref="btnRef"
      type="button"
      class="vsc-proj-btn"
      :class="{ 'is-open': picker.state.open, 'is-missing': currentMissing }"
      :title="headerTitle"
      :aria-expanded="hasWorkspaces ? picker.state.open : undefined"
      @click="picker.onHeaderClick"
    >
      <span class="vsc-proj-icon">
        <WorkspaceKindIcon :kind="headerKind" :size="14" />
      </span>
      <span class="vsc-proj-label">{{ headerLabel }}</span>
      <span v-if="hasWorkspaces" class="vsc-proj-caret" aria-hidden="true">
        <svg width="10" height="10" viewBox="0 0 10 10" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round">
          <path d="M2.2 3.8L5 6.6L7.8 3.8" />
        </svg>
      </span>
    </button>

    <WorkspacePicker
      :open="picker.state.open"
      :loaded="uiOpenFolder.loaded"
      :query="picker.state.query"
      :cloud="picker.filtered.value.cloud"
      :local="picker.filtered.value.local"
      :has-any="picker.hasAny.value"
      :current-key="currentKey"
      :active-key="picker.activeKey.value"
      @update:query="picker.setQuery"
      @pick="picker.pickEntry"
      @close="picker.close"
      @keydown="picker.onKeydown"
    />
  </div>
</template>
