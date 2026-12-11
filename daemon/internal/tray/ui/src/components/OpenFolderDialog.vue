<script setup>
// 「打开文件夹」管理对话框（B）：固定头/搜/底 + 独立列表滚动区。
import { computed, nextTick, ref, watch } from 'vue'
import WorkspaceKindIcon from './icons/WorkspaceKindIcon.vue'
import WorkspaceSection from './WorkspaceSection.vue'
import {
  addLocalFolder,
  closeFolderDialog,
  currentKey,
  openSelected,
  pickerSupported,
  pickFolder,
  removeLocalFolder,
  select,
  selectWorkspace,
  uiOpenFolder,
} from '../composables/useOpenFolder.js'
import { filterWorkspaces, workspaceKey } from '../composables/useWorkspaceFilter.js'

const query = ref('')
const showManual = ref(false)
const manualPath = ref('')
const dialogRef = ref(null)
const searchInputRef = ref(null)
const manualInputRef = ref(null)

const filtered = computed(() =>
  filterWorkspaces(uiOpenFolder.cloud, uiOpenFolder.local, query.value),
)
const hasAny = computed(
  () => uiOpenFolder.cloud.length > 0 || uiOpenFolder.local.length > 0,
)
const filteredEmpty = computed(
  () => filtered.value.cloud.length === 0 && filtered.value.local.length === 0,
)

// 「打开」按钮校验完整列表中的 selectedKey，筛选不影响选中态。
const canOpen = computed(() => {
  const key = uiOpenFolder.selectedKey
  if (!key) return false
  if (key.startsWith('cloud:')) {
    const id = key.slice('cloud:'.length)
    return uiOpenFolder.cloud.some((e) => String(e.projectId) === id && e.exists)
  }
  if (key.startsWith('local:')) {
    const id = key.slice('local:'.length)
    return uiOpenFolder.local.some((e) => String(e.id) === id && e.exists)
  }
  return false
})

const selectableKeys = computed(() => [
  ...filtered.value.cloud.filter((e) => e.exists).map((e) => workspaceKey(e, 'cloud')),
  ...filtered.value.local.filter((e) => e.exists).map((e) => workspaceKey(e, 'local')),
])

watch(
  () => uiOpenFolder.open,
  (open) => {
    if (!open) return
    query.value = ''
    showManual.value = false
    nextTick(() => {
      if (uiOpenFolder.focusSearch && searchInputRef.value) searchInputRef.value.focus()
      else if (dialogRef.value) dialogRef.value.focus()
    })
  },
)

const toggleManual = () => {
  showManual.value = !showManual.value
  if (showManual.value) {
    nextTick(() => manualInputRef.value && manualInputRef.value.focus())
  }
}

const onAddManual = async () => {
  const path = manualPath.value.trim()
  if (path === '') return
  const ok = await addLocalFolder(path)
  if (ok) {
    manualPath.value = ''
    showManual.value = false
  }
}

const stepSelection = (delta) => {
  const keys = selectableKeys.value
  if (keys.length === 0) return
  const idx = keys.indexOf(uiOpenFolder.selectedKey)
  const next = idx < 0
    ? keys[delta > 0 ? 0 : keys.length - 1]
    : keys[(idx + delta + keys.length) % keys.length]
  select(next)
  nextTick(() => {
    const el = dialogRef.value && dialogRef.value.querySelector('.vsc-dlg-row.is-selected')
    if (el && el.scrollIntoView) el.scrollIntoView({ block: 'nearest' })
  })
}

const onDialogKeydown = (event) => {
  if (event.key === 'Escape') {
    event.preventDefault()
    closeFolderDialog()
    return
  }
  if (event.target && event.target.closest && event.target.closest('.vsc-dialog-manual')) return
  if (event.key === 'ArrowDown') {
    event.preventDefault()
    stepSelection(1)
  } else if (event.key === 'ArrowUp') {
    event.preventDefault()
    stepSelection(-1)
  } else if (event.key === 'Enter') {
    if (event.target && event.target.tagName === 'BUTTON') return
    if (canOpen.value) {
      event.preventDefault()
      openSelected()
    }
  }
}

const onOpenRow = (entry, kind) => {
  if (!entry.exists) return
  selectWorkspace(kind === 'cloud' ? entry.projectId : entry.id, kind)
}
</script>

<template>
  <div v-if="uiOpenFolder.open" class="vsc-dialog-backdrop" @mousedown.self="closeFolderDialog">
    <div
      ref="dialogRef"
      class="vsc-dialog vsc-dialog-picker"
      role="dialog"
      aria-label="打开文件夹"
      tabindex="-1"
      @keydown="onDialogKeydown"
    >
      <div class="vsc-dlg-head">
        <div class="vsc-dlg-title">打开文件夹</div>
        <button
          type="button"
          class="vsc-dlg-close"
          aria-label="关闭"
          @click="closeFolderDialog"
        >
          ✕
        </button>
      </div>

      <div class="vsc-dlg-search">
        <input
          ref="searchInputRef"
          v-model="query"
          class="vsc-dlg-search-input"
          type="text"
          autocomplete="off"
          placeholder="筛选名称或路径…"
        />
      </div>

      <div v-if="uiOpenFolder.error" class="vsc-dialog-error">{{ uiOpenFolder.error }}</div>
      <div v-else />

      <div class="vsc-dialog-body">
        <div v-if="uiOpenFolder.loading && !hasAny" class="vsc-dialog-empty">正在读取…</div>
        <div v-else-if="!hasAny" class="vsc-dialog-empty">
          <div>还没有打开过文件夹</div>
          <div class="vsc-dialog-empty-hint">
            {{ pickerSupported ? '用下面的「浏览…」选一个目录' : '用下面的「输入路径」添加一个目录' }}
          </div>
        </div>
        <div v-else-if="filteredEmpty" class="vsc-dialog-empty">没有匹配的工作区</div>

        <template v-else>
          <WorkspaceSection
            v-if="filtered.cloud.length > 0"
            title="云端项目"
            note="改动会同步回云端"
            kind="cloud"
            :items="filtered.cloud"
            :current-key="currentKey"
            :selected-key="uiOpenFolder.selectedKey"
            @select="select"
            @open="onOpenRow($event, 'cloud')"
          />
          <WorkspaceSection
            v-if="filtered.local.length > 0"
            title="最近打开的本地文件夹"
            note="按最近打开时间排序"
            kind="local"
            :items="filtered.local"
            :current-key="currentKey"
            :selected-key="uiOpenFolder.selectedKey"
            @select="select"
            @open="onOpenRow($event, 'local')"
            @remove="removeLocalFolder"
          />
        </template>
      </div>

      <div v-if="showManual" class="vsc-dialog-manual">
        <input
          ref="manualInputRef"
          v-model="manualPath"
          class="vsc-dialog-input"
          type="text"
          autocomplete="off"
          placeholder="输入目录的绝对路径"
          @keydown.enter.stop="onAddManual"
          @keydown.escape.stop="showManual = false"
        />
        <button type="button" class="vsc-dlg-btn vsc-dlg-btn-primary" @click="onAddManual">添加</button>
      </div>
      <div v-else />

      <div class="vsc-dlg-foot">
        <button
          v-if="pickerSupported"
          type="button"
          class="vsc-dlg-btn"
          :disabled="uiOpenFolder.picking"
          @click="pickFolder"
        >
          <WorkspaceKindIcon kind="local" :size="13" />
          <span>{{ uiOpenFolder.picking ? '等待选择…' : '浏览…' }}</span>
        </button>
        <button
          type="button"
          class="vsc-dlg-btn"
          :class="{ 'is-active': showManual }"
          @click="toggleManual"
        >
          输入路径
        </button>
        <span class="vsc-dlg-spacer"></span>
        <button type="button" class="vsc-dlg-btn vsc-dlg-btn-ghost" @click="closeFolderDialog">
          取消
        </button>
        <button
          type="button"
          class="vsc-dlg-btn vsc-dlg-btn-primary"
          :disabled="!canOpen"
          @click="openSelected"
        >
          打开
        </button>
      </div>
    </div>
  </div>
</template>
