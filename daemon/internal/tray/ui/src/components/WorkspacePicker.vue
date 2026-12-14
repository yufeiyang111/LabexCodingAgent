<script setup>
// Side Bar 头部工作区下拉面板（C）：云端项目（按需下载）、已绑定目录与最近打开、底栏管理对话框。
import { computed, nextTick, ref, watch } from 'vue'
import WorkspaceKindIcon from './icons/WorkspaceKindIcon.vue'
import { formatBytes, pathTail, workspaceLabel } from '../composables/labels.js'
import { uiAccount } from '../composables/useAccount.js'
import {
  isProjectTransferring,
  openOrDownloadCloudProject,
  uiCloudProjects,
} from '../composables/useCloudProjects.js'
import { openFolderDialog } from '../composables/useOpenFolder.js'
import { workspaceKey } from '../composables/useWorkspaceFilter.js'
import { appHost } from '../composables/workbenchBridge.js'

const props = defineProps({
  open: { type: Boolean, default: false },
  loaded: { type: Boolean, default: true },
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

const filteredCloudProjects = computed(() => {
  const q = String(props.query || '').trim().toLowerCase()
  const list = uiCloudProjects.projects || []
  if (!q) return list
  return list.filter(
    (p) =>
      String(p.projectName || '').toLowerCase().includes(q) ||
      String(p.projectId || '').includes(q),
  )
})

const hasSyncedOrLocal = computed(() => props.cloud.length > 0 || props.local.length > 0)

const projectStatusLabel = (proj) => {
  if (isProjectTransferring(proj.projectId) || proj.transferring) return '正在下载…'
  return proj.downloaded ? '已下载' : '未下载'
}

const projectStatusClass = (proj) => ({
  'is-transferring': isProjectTransferring(proj.projectId) || proj.transferring,
  'is-downloaded': proj.downloaded && !isProjectTransferring(proj.projectId),
})

const onPickCloudAccount = async (proj) => {
  if (proj.downloaded) emit('close')
  const ok = await openOrDownloadCloudProject(proj)
  if (ok) emit('close')
}

const onGoLogin = () => {
  emit('close')
  if (appHost.value && appHost.value.openAccountModal) {
    appHost.value.openAccountModal('login')
    return
  }
  if (appHost.value && appHost.value.gotoPage) appHost.value.gotoPage('settings')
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
      <div v-if="!loaded && !hasAny" class="vsc-picker-empty">正在读取…</div>
      <div v-else-if="!hasAny && !uiAccount.loggedIn && cloud.length === 0 && local.length === 0" class="vsc-picker-empty">
        还没有打开过文件夹
      </div>
      <div v-else-if="!hasSyncedOrLocal && filteredCloudProjects.length === 0 && uiAccount.loggedIn && uiCloudProjects.loaded && !uiCloudProjects.loading && query.trim() !== ''" class="vsc-picker-empty">
        没有匹配的工作区
      </div>

      <div class="vsc-picker-sec-head">
        <span class="vsc-picker-sec-title">云端项目</span>
        <span v-if="uiAccount.loggedIn" class="vsc-picker-count">{{ filteredCloudProjects.length }}</span>
      </div>
      <div v-if="!uiAccount.loggedIn" class="vsc-picker-guide">
        <span>登录后可查看并下载云端项目</span>
        <button type="button" class="vsc-picker-link" @click="onGoLogin">立即登录</button>
      </div>
      <template v-else>
        <div v-if="uiCloudProjects.error" class="vsc-picker-error">{{ uiCloudProjects.error }}</div>
        <div v-if="uiCloudProjects.loading && !uiCloudProjects.loaded" class="vsc-picker-empty">
          正在读取云端项目…
        </div>
        <div v-else-if="uiCloudProjects.loaded && uiCloudProjects.projects.length === 0" class="vsc-picker-empty">
          暂无云端项目
        </div>
        <button
          v-for="proj in filteredCloudProjects"
          :key="`acc-${proj.projectId}`"
          type="button"
          class="vsc-pick-row"
          :class="{ 'is-disabled': isProjectTransferring(proj.projectId) }"
          :disabled="isProjectTransferring(proj.projectId)"
          :title="proj.localPath || proj.projectName"
          @click="onPickCloudAccount(proj)"
        >
          <span class="vsc-pick-icon is-cloud"><WorkspaceKindIcon kind="cloud" :size="13" /></span>
          <span class="vsc-pick-name">{{ proj.projectName || `项目 ${proj.projectId}` }}</span>
          <span class="vsc-pick-meta mono">{{ proj.fileCount }} 文件 · {{ formatBytes(proj.totalSize) }}</span>
          <span class="vsc-pick-status" :class="projectStatusClass(proj)">{{ projectStatusLabel(proj) }}</span>
        </button>
      </template>

      <template v-if="cloud.length > 0">
        <div class="vsc-picker-sec-head">
          <span class="vsc-picker-sec-title">已同步目录</span>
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
        <span>打开文件夹…</span>
      </button>
      <button type="button" class="vsc-picker-btn" @click="onManage">管理…</button>
    </div>
  </div>
</template>
