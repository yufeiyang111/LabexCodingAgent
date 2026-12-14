<script setup>
// 同步控制与运行观测：立即同步、活跃同步、最近结果、能力表。
//
// 行派生在 composables/syncRows.js：「未知 state 绝不误报完成」是契约，
// 组件只渲染，不重复判定。
import { computed } from 'vue'
import AppIcon from './icons/AppIcon.vue'
import SyncTimeline from './SyncTimeline.vue'
import { activeSyncRows, recentSyncRows } from '../composables/syncRows.js'

const props = defineProps({
  snapshot: { type: Object, default: null },
  activeSyncs: { type: Array, default: () => [] },
  syncReason: { type: String, default: '' },
  syncFeedback: { type: Object, default: null },
})

const emit = defineEmits(['sync'])

const caps = computed(() => (props.snapshot && props.snapshot.capabilities) || {})

const syncStateText = computed(() => {
  const s = props.snapshot
  if (!s) return '空闲'
  if (s.syncing || props.activeSyncs.length > 0) {
    return `同步中（${props.activeSyncs.length || 1} 项活动）`
  }
  return s.lastSyncMessage || '空闲'
})

const syncNote = computed(() => props.syncReason || '点击将同步本机所有已绑定本地目录。')

const activeRows = computed(() => activeSyncRows(props.activeSyncs))

const recentRows = computed(() =>
  recentSyncRows(props.snapshot && props.snapshot.recentSyncs),
)
</script>

<template>
  <section class="card">
    <div class="card-head">
      <h2 class="card-title"><AppIcon name="sync" /><span>同步控制与运行观测</span></h2>
      <span class="tag-pill">{{ syncStateText }}</span>
    </div>

    <div class="action-bar">
      <button type="button" class="btn is-primary" :disabled="Boolean(syncReason)" @click="emit('sync')">
        立即同步此电脑的全部项目
      </button>
      <span class="action-note">{{ syncNote }}</span>
    </div>
    <div
      v-if="syncFeedback && syncFeedback.message"
      class="feedback"
      :class="{
        'is-danger': syncFeedback.kind === 'danger',
        'is-info': syncFeedback.kind === 'info',
      }"
    >
      {{ syncFeedback.message }}
    </div>

    <div class="meta-grid">
      <div class="meta-item">
        <span class="meta-label">文件同步（sync）</span>
        <span class="meta-value">{{ caps.sync ? '已启用' : '未启用' }}</span>
      </div>
      <div class="meta-item">
        <span class="meta-label">命令规则集（D2）</span>
        <span class="meta-value">{{ caps.ruleset ? '已启用' : '尚未启用（D2 未落地）' }}</span>
      </div>
      <div class="meta-item">
        <span class="meta-label">本机执行日志（D3）</span>
        <span class="meta-value">{{ caps.exec ? '已启用' : '尚未启用（D3 未落地）' }}</span>
      </div>
    </div>

    <div class="section-subhead">
      <h3 class="section-subtitle">当前同步活动</h3>
      <span class="tag-pill">{{ activeSyncs.length }} 项</span>
    </div>
    <SyncTimeline :rows="activeRows" empty-text="当前无进行中的同步活动。" />

    <div class="section-subhead">
      <h3 class="section-subtitle">最近同步结果</h3>
    </div>
    <SyncTimeline :rows="recentRows" empty-text="本次运行尚未收到同步记录。" />
  </section>
</template>
