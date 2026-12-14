<script setup>
// 设置：通用设置（开机自启、存储位置）、配对、存储管理。
//
// 存储位置只写注册表并提示重启，不热切换：状态目录决定 IPC 管道名与 runtime 锁路径，
// 运行中修改会让正在跑的 service 失联。主题切换沿用侧边栏入口，不在这里重复。
import { computed, onMounted, ref } from 'vue'
import AppIcon from '../components/icons/AppIcon.vue'
import AccountPanel from '../components/AccountPanel.vue'
import PairingPanel from '../components/PairingPanel.vue'
import StoragePanel from '../components/StoragePanel.vue'
import { loadAccountState } from '../composables/useAccount.js'
import { sessionUnavailableReason } from '../composables/useSession.js'
import {
  loadSettings,
  uiSettings,
  updateProjectStorageDir,
  updateSettings,
} from '../composables/useSettings.js'
import { uiState } from '../composables/useDesktopState.js'

const snapshot = computed(() => uiState.snapshot)
const settings = computed(() => uiSettings.settings)
const settingsReason = computed(() => sessionUnavailableReason('settings'))
const stateDirInput = ref('')
const projectDirInput = ref('')

const autoStartSupported = computed(() => Boolean(settings.value && settings.value.autoStartSupported))
const stateDirSupported = computed(() => Boolean(settings.value && settings.value.stateDirSupported))
const projectStorageIsDefault = computed(() => Boolean(settings.value && settings.value.projectStorageIsDefault))

onMounted(() => {
  loadSettings()
  loadAccountState()
})

const toggleAutoStart = (event) => {
  updateSettings({ autoStart: Boolean(event.target.checked) })
}

const saveStateDir = () => {
  if (stateDirInput.value === '') return
  updateSettings({ stateDir: stateDirInput.value })
}

const saveProjectStorageDir = () => {
  const dir = projectDirInput.value.trim()
  if (!dir) return
  updateProjectStorageDir(dir)
}

const resetProjectStorageDir = () => {
  projectDirInput.value = ''
  updateProjectStorageDir('')
}
</script>

<template>
  <div class="container">
    <div v-if="uiSettings.error" class="alert is-danger">设置不可用：{{ uiSettings.error }}</div>

    <AccountPanel :snapshot="snapshot" />

    <section class="card">
      <div class="card-head">
        <h2 class="card-title"><AppIcon name="settings" /><span>通用设置</span></h2>
        <span class="tag-pill">{{ uiSettings.loading ? '读取中…' : '已同步' }}</span>
      </div>

      <div class="switch-row">
        <div class="field">
          <span class="field-label">开机自启</span>
          <span class="field-hint">
            {{
              autoStartSupported
                ? '登录后自动启动后台服务（labex-daemon desktop-service）。'
                : '当前平台不支持开机自启。'
            }}
          </span>
        </div>
        <input
          type="checkbox"
          :checked="Boolean(settings && settings.autoStart)"
          :disabled="Boolean(settingsReason) || !autoStartSupported || uiSettings.settingsSubmitting"
          @change="toggleAutoStart"
        />
      </div>

      <div class="field">
        <span class="field-label">当前状态目录</span>
        <span class="mono">{{ (settings && settings.stateDir) || '—' }}</span>
      </div>

      <div class="field">
        <label class="field-label" for="state-dir-input">修改存储位置（重启后生效）</label>
        <input
          id="state-dir-input"
          v-model="stateDirInput"
          class="field-input"
          type="text"
          placeholder="绝对路径，例如 D:\LabexAgent\state"
          autocomplete="off"
          :disabled="!stateDirSupported || Boolean(settingsReason)"
        />
        <span class="field-hint">
          统计历史随状态目录迁移而清空，不迁移；journal 与游标保留在原目录，需手动处理。
        </span>
      </div>

      <div class="action-bar">
        <button
          type="button"
          class="btn is-primary"
          :disabled="
            Boolean(settingsReason) ||
              !stateDirSupported ||
              uiSettings.settingsSubmitting ||
              stateDirInput === ''
          "
          @click="saveStateDir"
        >
          {{ uiSettings.settingsSubmitting ? '正在写入…' : '保存存储位置' }}
        </button>
        <span class="action-note">{{ settingsReason || '修改后需要重启后台服务才生效。' }}</span>
      </div>

      <div
        v-if="uiSettings.settingsFeedback && uiSettings.settingsFeedback.message"
        class="feedback"
        :class="{
          'is-danger': uiSettings.settingsFeedback.kind === 'danger',
          'is-info': uiSettings.settingsFeedback.kind === 'info',
        }"
      >
        {{ uiSettings.settingsFeedback.message }}
      </div>
    </section>

    <section class="card">
      <div class="card-head">
        <h2 class="card-title"><AppIcon name="cloud" /><span>云端项目存储位置</span></h2>
        <span class="tag-pill">{{ projectStorageIsDefault ? '默认位置' : '自定义位置' }}</span>
      </div>

      <div class="field">
        <span class="field-label">当前存储路径</span>
        <span class="mono">{{ (settings && settings.projectStorageDir) || '—' }}</span>
      </div>

      <div class="field">
        <label class="field-label" for="project-storage-input">修改云端项目存储位置</label>
        <input
          id="project-storage-input"
          v-model="projectDirInput"
          class="field-input"
          type="text"
          placeholder="绝对路径（不包含 ..），例如 D:\LabexProjects"
          autocomplete="off"
          :disabled="Boolean(settingsReason) || uiSettings.projectStorageSubmitting"
        />
        <span class="field-hint">
          仅影响之后新下载的云端项目，不会迁移已下载到本地的项目目录。
        </span>
      </div>

      <div class="action-bar">
        <button
          type="button"
          class="btn is-primary"
          :disabled="Boolean(settingsReason) || uiSettings.projectStorageSubmitting || projectDirInput.trim() === ''"
          @click="saveProjectStorageDir"
        >
          {{ uiSettings.projectStorageSubmitting ? '正在保存…' : '修改' }}
        </button>
        <button
          v-if="!projectStorageIsDefault"
          type="button"
          class="btn"
          :disabled="Boolean(settingsReason) || uiSettings.projectStorageSubmitting"
          @click="resetProjectStorageDir"
        >
          恢复默认
        </button>
      </div>

      <div
        v-if="uiSettings.projectStorageFeedback && uiSettings.projectStorageFeedback.message"
        class="feedback"
        :class="{
          'is-danger': uiSettings.projectStorageFeedback.kind === 'danger',
          'is-info': uiSettings.projectStorageFeedback.kind === 'info',
        }"
      >
        {{ uiSettings.projectStorageFeedback.message }}
      </div>
    </section>

    <PairingPanel :snapshot="snapshot" />

    <StoragePanel />
  </div>
</template>
