<script setup>
// 存储管理：占用、清理统计历史与 UI 缓存。
//
// journal 只显示占用、不提供删除：它是回滚依据，删了会丢回滚能力并可能破坏同步位置。
import { computed } from 'vue'
import AppIcon from './icons/AppIcon.vue'
import { formatBytes } from '../composables/labels.js'
import { sessionUnavailableReason } from '../composables/useSession.js'
import {
  CLEAN_TARGETS,
  cancelCleanConfirm,
  confirmClean,
  openCleanConfirm,
  uiSettings,
} from '../composables/useSettings.js'

const usage = computed(() => (uiSettings.settings && uiSettings.settings.usage) || null)
const cleanReason = computed(() => sessionUnavailableReason('settings'))

const rows = computed(() => {
  if (!usage.value) return []
  return [
    { name: 'journal（回滚依据）', entry: usage.value.journal },
    { name: '统计数据库', entry: usage.value.stats },
    { name: 'UI 缓存', entry: usage.value.uiProfile },
    { name: '锁文件', entry: usage.value.locks },
  ]
})

const confirmSpec = computed(() => CLEAN_TARGETS[uiSettings.cleanConfirmKey] || null)
const cleanActions = computed(() =>
  Object.entries(CLEAN_TARGETS).map(([key, spec]) => ({ key, label: spec.label })),
)
</script>

<template>
  <section class="card">
    <div class="card-head">
      <h2 class="card-title"><AppIcon name="storage" /><span>存储管理</span></h2>
      <span class="tag-pill mono">{{ usage ? formatBytes(usage.totalBytes) : '—' }}</span>
    </div>

    <div v-if="!usage" class="empty-note">正在读取存储占用…</div>

    <table v-else class="storage-table">
      <thead>
        <tr>
          <th>分项</th>
          <th>文件数</th>
          <th>占用</th>
        </tr>
      </thead>
      <tbody>
        <tr>
          <td>状态目录合计</td>
          <td class="is-num">{{ usage.totalFiles }}</td>
          <td class="is-num">{{ formatBytes(usage.totalBytes) }}</td>
        </tr>
        <tr v-for="row in rows" :key="row.name">
          <td>{{ row.name }}</td>
          <td class="is-num">{{ row.entry ? row.entry.files : 0 }}</td>
          <td class="is-num">{{ formatBytes(row.entry ? row.entry.bytes : 0) }}</td>
        </tr>
      </tbody>
    </table>

    <div class="action-bar">
      <button
        v-for="action in cleanActions"
        :key="action.key"
        type="button"
        class="btn"
        :disabled="Boolean(cleanReason) || uiSettings.cleanSubmitting || !usage"
        @click="openCleanConfirm(action.key)"
      >
        {{ action.label }}
      </button>
    </div>
    <div class="action-note">
      {{
        cleanReason ||
          '清理统计历史只丢历史统计，不影响同步；清理 UI 缓存会丢 WebView2 缓存与登录态，需先关闭所有窗口。journal 不提供清理。'
      }}
    </div>

    <div v-if="confirmSpec" class="confirm-panel">
      <p class="confirm-text">确认{{ confirmSpec.label }}？该操作不可撤销。</p>
      <div class="action-bar">
        <button
          type="button"
          class="btn is-danger"
          :disabled="uiSettings.cleanSubmitting"
          @click="confirmClean"
        >
          确认{{ confirmSpec.label }}
        </button>
        <button type="button" class="btn" :disabled="uiSettings.cleanSubmitting" @click="cancelCleanConfirm">
          取消
        </button>
      </div>
    </div>

    <div
      v-if="uiSettings.cleanFeedback && uiSettings.cleanFeedback.message"
      class="feedback"
      :class="{
        'is-danger': uiSettings.cleanFeedback.kind === 'danger',
        'is-info': uiSettings.cleanFeedback.kind === 'info',
      }"
    >
      {{ uiSettings.cleanFeedback.message }}
    </div>
  </section>
</template>
