<script setup>
// 「打开文件夹」对话框：云端项目在上、最近打开的本地文件夹在下。
//
// 云端项目来自 config.json 的 bindings；本地文件夹是用户手工打开的目录，不属于任何
// 云端项目。目录不存在的项禁用并标记：点进去只会得到后端的「目录不存在」。
import { computed, ref, watch } from 'vue'
import {
  addLocalFolder,
  closeFolderDialog,
  pickerSupported,
  pickFolder,
  readStoredWorkspaceId,
  removeLocalFolder,
  selectWorkspace,
  uiOpenFolder,
} from '../composables/useOpenFolder.js'

const manualPath = ref('')
const cloud = computed(() => uiOpenFolder.cloud)
const local = computed(() => uiOpenFolder.local)
const empty = computed(() => cloud.value.length === 0 && local.value.length === 0)
// 当前打开的工作区：与工作台用同一个 localStorage 键，高亮用。
// 必须在对话框打开时读：这个组件在 App 挂载时就在了，比工作台恢复上次工作区早。
const currentId = ref('')
watch(
  () => uiOpenFolder.open,
  (open) => {
    if (open) currentId.value = readStoredWorkspaceId()
  },
)

const cloudLabel = (entry) => entry.name || `项目 ${entry.projectId}`

const onCloudClick = (entry) => {
  if (!entry.exists) return
  selectWorkspace(entry.projectId, 'cloud')
}

const onLocalClick = (entry) => {
  if (!entry.exists) return
  selectWorkspace(entry.id, 'local')
}

const onAddManual = async () => {
  const path = manualPath.value.trim()
  if (path === '') return
  const ok = await addLocalFolder(path)
  if (ok) manualPath.value = ''
}

const onClose = () => closeFolderDialog()
</script>

<template>
  <div v-if="uiOpenFolder.open" class="vsc-dialog-backdrop" @mousedown.self="onClose">
    <div class="vsc-dialog" role="dialog" aria-label="打开文件夹">
      <div class="vsc-dialog-title">打开文件夹</div>

      <div v-if="uiOpenFolder.error" class="vsc-dialog-error">{{ uiOpenFolder.error }}</div>
      <div v-else-if="uiOpenFolder.loading" class="vsc-dialog-note">正在读取…</div>

      <div v-if="empty && !uiOpenFolder.loading" class="vsc-dialog-empty">还没有打开过文件夹</div>

      <template v-if="cloud.length > 0">
        <div class="vsc-dialog-section">云端项目</div>
        <button
          v-for="entry in cloud"
          :key="`cloud-${entry.projectId}`"
          type="button"
          class="vsc-dialog-item"
          :class="{ 'is-selected': String(entry.projectId) === currentId }"
          :disabled="!entry.exists"
          @click="onCloudClick(entry)"
        >
          <span class="vsc-dialog-item-name">{{ cloudLabel(entry) }}</span>
          <span class="vsc-dialog-item-path mono">
            {{ entry.path }}<template v-if="!entry.exists"> · ⚠ 目录不存在</template>
          </span>
        </button>
      </template>

      <template v-if="local.length > 0">
        <div class="vsc-dialog-section">最近打开的本地文件夹</div>
        <div v-for="entry in local" :key="`local-${entry.id}`" class="vsc-dialog-row">
          <button
            type="button"
            class="vsc-dialog-item"
            :class="{ 'is-selected': String(entry.id) === currentId }"
            :disabled="!entry.exists"
            @click="onLocalClick(entry)"
          >
            <span class="vsc-dialog-item-name">{{ entry.name }}</span>
            <span class="vsc-dialog-item-path mono">
              {{ entry.path }}<template v-if="!entry.exists"> · ⚠ 目录不存在</template>
            </span>
          </button>
          <button
            type="button"
            class="vsc-dialog-remove"
            title="从列表移除（不删磁盘内容）"
            @click="removeLocalFolder(entry.id)"
          >
            移除
          </button>
        </div>
      </template>

      <div class="vsc-dialog-manual">
        <input
          v-model="manualPath"
          class="vsc-dialog-input"
          type="text"
          autocomplete="off"
          placeholder="或手动输入目录的绝对路径"
          @keydown.enter="onAddManual"
        />
        <button type="button" class="vsc-dialog-button" @click="onAddManual">添加</button>
      </div>

      <div class="vsc-dialog-actions">
        <button
          v-if="pickerSupported"
          type="button"
          class="vsc-dialog-button"
          :disabled="uiOpenFolder.picking"
          @click="pickFolder"
        >
          {{ uiOpenFolder.picking ? '等待选择…' : '浏览…' }}
        </button>
        <button type="button" class="vsc-dialog-button" @click="onClose">取消</button>
      </div>
    </div>
  </div>
</template>
