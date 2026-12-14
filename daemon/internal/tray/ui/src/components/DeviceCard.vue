<script setup>
// 设备与连接区块：设备名、设备 ID、云端地址、凭据位置、待办、状态目录。
//
// deviceId 的三态判定是契约：空 ID 不等于「未配对」，只有确认无凭据
// （pairedKnown && !paired）才是未配对；状态未知时显示「状态未知」。
import { computed } from 'vue'
import AppIcon from './icons/AppIcon.vue'
import { RELEASE_DOWNLOAD_URL } from '../constants.js'

const props = defineProps({
  snapshot: { type: Object, default: null },
  platformBadge: { type: String, default: '-' },
  refreshing: { type: Boolean, default: false },
  shuttingDown: { type: Boolean, default: false },
  webDevicesHref: { type: String, default: '#' },
  hasServerURL: { type: Boolean, default: false },
})

const emit = defineEmits(['refresh'])

const deviceIdText = computed(() => {
  const s = props.snapshot
  if (!s) return '-'
  if (s.deviceId) return s.deviceId
  if (s.pairedKnown === false) return '状态未知'
  if (s.paired === false) return '未配对'
  return '-'
})

const pendingText = computed(() => {
  const s = props.snapshot
  if (!s) return '0'
  const pending = Array.isArray(s.pendingWorkspaces) ? s.pendingWorkspaces : []
  return pending.length > 0
    ? `${s.pendingCount} 条（项目 ${pending.join(', ')}）`
    : String(s.pendingCount || 0)
})
</script>

<template>
  <section class="card">
    <div class="card-head">
      <h2 class="card-title"><AppIcon name="device" /><span>设备与连接</span></h2>
      <div class="action-bar">
        <span class="tag-pill mono">{{ platformBadge }}</span>
        <button type="button" class="btn" :disabled="shuttingDown || refreshing" @click="emit('refresh')">
          {{ refreshing ? '刷新中…' : '刷新状态' }}
        </button>
        <a
          v-if="hasServerURL"
          class="btn is-primary"
          :href="webDevicesHref"
          target="_blank"
          rel="noopener noreferrer"
        >
          网页设备管理
        </a>
        <a
          class="btn"
          :href="RELEASE_DOWNLOAD_URL"
          target="_blank"
          rel="noopener noreferrer"
        >
          发布下载页
        </a>
      </div>
    </div>
    <div class="meta-grid">
      <div class="meta-item">
        <span class="meta-label">设备名</span>
        <span class="meta-value">{{ (snapshot && snapshot.deviceName) || '-' }}</span>
      </div>
      <div class="meta-item">
        <span class="meta-label">设备 ID</span>
        <span class="meta-value mono">{{ deviceIdText }}</span>
      </div>
      <div class="meta-item">
        <span class="meta-label">云端地址</span>
        <span class="meta-value mono">{{ (snapshot && snapshot.serverUrl) || '-' }}</span>
      </div>
      <div class="meta-item">
        <span class="meta-label">凭据存储位置</span>
        <span class="meta-value">{{ (snapshot && snapshot.credentialLocation) || '-' }}</span>
      </div>
      <div class="meta-item">
        <span class="meta-label">离线待办工作区</span>
        <span class="meta-value">{{ pendingText }}</span>
      </div>
      <div class="meta-item">
        <span class="meta-label">配置与数据目录</span>
        <span class="meta-value mono">{{ (snapshot && snapshot.stateDir) || '-' }}</span>
      </div>
    </div>
  </section>
</template>
