<script setup>
// Side Bar 头部工作区下拉面板（C）：快速筛选、一键切换、底栏进入管理对话框。
import { nextTick, ref, watch } from 'vue'
import WorkspaceKindIcon from './icons/WorkspaceKindIcon.vue'
import { pathTail, workspaceLabel } from '../composables/labels.js'
import { openFolderDialog } from '../composables/useOpenFolder.js'
import { workspaceKey } from '../composables/useWorkspaceFilter.js'

const props = defineProps({
  open: { type: Boolean, default: false },
  query: { type: String, default: '' },
  cloud: { type: Array, default: () => [] },
  local: { type: Array, default: () => [] },
  hasAny: { type: Boolean, default: false },
  currentKey: { type: String, default: '' },
  activeKey: { type: String, default: '' },
})

const emit = defineEmits(['update:query', 'pick', 'close', 'keydown'])

const panelRef = ref(null)
const searchInputRef = ref(null)

watch(
  () => props.open,
  (isOpen) => {
    if (isOpen) nextTick(() => searchInputRef.value && searchInputRef.value.focus())
  },
)

watch(
  () => props.activeKey,
  () => {
    nextTick(() => {
      const el = panelRef.value && panelRef.value.querySelector('.vsc-pick-row.is-focused')
      if (el && el.scrollIntoView) el.scrollIntoView({ block: 'nearest' })
    })
  },
)

const onKeydown = (event) => {
  if (event.key === 'Tab' && panelRef.value) {
    const focusables = [...panelRef.value.querySelectorAll('input, button:not(:disabled)')]
    if (focusables.length > 0) {
      const idx = focusables.indexOf(document.activeElement)
      const nextIdx = event.shiftKey
        ? (idx <= 0 ? focusables.length - 1 : idx - 1)
        : (idx + 1) % focusables.length
      event.preventDefault()
      focusables[nextIdx].focus()
    }
    return
  }
  if (event.key === 'Enter' && event.target && event.target.tagName === 'BUTTON') return
  emit('keydown', event)
}

const onOpenFolder = () => {
  emit('close')
  openFolderDialog()
}

const onManage = () => {
  emit('close')
  openFolderDialog({ focusSearch: true })
}
</script>

<template>
  <div v-if="open" ref="panelRef" class="vsc-picker" @keydown="onKeydown">
    <div class="vsc-picker-search">
      <input
        ref="searchInputRef"
        :value="query"
        class="vsc-picker-input"
        type="text"
        autocomplete="off"
        placeholder="筛选工作区…"
        @input="emit('update:query', $event.target.value)"
      />
    </div>

    <div class="vsc-picker-list">
      <div v-if="!hasAny" class="vsc-picker-empty">还没有打开过文件夹</div>
      <div v-else-if="cloud.length === 0 && local.length === 0" class="vsc-picker-empty">
        没有匹配的工作区
      </div>

      <template v-if="cloud.length > 0">
        <div class="vsc-picker-sec-head">
          <span class="vsc-picker-sec-title">云端项目</span>
          <span class="vsc-picker-count">{{ cloud.length }}</span>
        </div>
        <button
          v-for="entry in cloud"
          :key="`cloud-${entry.projectId}`"
          type="button"
          class="vsc-pick-row"
          :class="{
            'is-current': workspaceKey(entry, 'cloud') === currentKey,
            'is-focused': workspaceKey(entry, 'cloud') === activeKey,
            'is-disabled': !entry.exists,
          }"
          :disabled="!entry.exists"
          :title="entry.path"
          @click="emit('pick', entry, 'cloud')"
        >
          <span class="vsc-pick-icon is-cloud"><WorkspaceKindIcon kind="cloud" :size="13" /></span>
          <span class="vsc-pick-name">{{ workspaceLabel(entry) }}</span>
          <span v-if="!entry.exists" class="vsc-pick-warn" title="目录不存在">⚠</span>
          <span v-else class="vsc-pick-path mono">{{ pathTail(entry.path) }}</span>
        </button>
      </template>

      <template v-if="local.length > 0">
        <div class="vsc-picker-sec-head">
          <span class="vsc-picker-sec-title">最近打开</span>
          <span class="vsc-picker-count">{{ local.length }}</span>
        </div>
        <button
          v-for="entry in local"
          :key="`local-${entry.id}`"
          type="button"
          class="vsc-pick-row"
          :class="{
            'is-current': workspaceKey(entry, 'local') === currentKey,
            'is-focused': workspaceKey(entry, 'local') === activeKey,
            'is-disabled': !entry.exists,
          }"
          :disabled="!entry.exists"
          :title="entry.path"
          @click="emit('pick', entry, 'local')"
        >
          <span class="vsc-pick-icon is-local"><WorkspaceKindIcon kind="local" :size="13" /></span>
          <span class="vsc-pick-name">{{ workspaceLabel(entry) }}</span>
          <span v-if="!entry.exists" class="vsc-pick-warn" title="目录不存在">⚠</span>
          <span v-else class="vsc-pick-path mono">{{ pathTail(entry.path) }}</span>
        </button>
      </template>
    </div>

    <div class="vsc-picker-foot">
      <button type="button" class="vsc-picker-btn vsc-picker-btn-primary" @click="onOpenFolder">
        <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true">
          <path d="M12 5v14M5 12h14" />
        </svg>
        <span>打开文件夹…</span>
      </button>
      <button type="button" class="vsc-picker-btn" @click="onManage">管理…</button>
    </div>
  </div>
</template>
