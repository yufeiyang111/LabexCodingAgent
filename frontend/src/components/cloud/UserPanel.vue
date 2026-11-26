<template>
  <div class="user-panel">
    <div class="user-info">
      <span class="user-name">{{ displayName }}<template v-if="userStore.userInfo">，欢迎回来</template></span>
    </div>
    <div class="user-actions">
      <el-button
        class="user-device-btn"
        :icon="Monitor"
        link
        :title="pendingDeviceCount > 0 ? `设备管理（${pendingDeviceCount} 台待确认）` : '设备管理'"
        @click="openDevices"
      >
        <span>设备</span>
        <span v-if="pendingDeviceCount > 0" class="user-device-badge">{{ pendingDeviceCount }}</span>
      </el-button>
      <UserDetailButton />
      <LogoutButton />
    </div>
  </div>
</template>

<script setup>
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { Monitor } from '@element-plus/icons-vue'
import { deviceApi } from '@/api'
import { countPendingDevices } from '@/composables/device/deviceHelpers'
import { useUserStore } from '@/stores/user'
import UserDetailButton from './UserDetailButton.vue'
import LogoutButton from './LogoutButton.vue'

const router = useRouter()
const userStore = useUserStore()
const pendingDeviceCount = ref(0)

const displayName = computed(() => {
  const info = userStore.userInfo
  if (!info) return ''
  return info.displayName || info.username || '用户'
})

function openDevices() {
  router.push({ name: 'Devices' })
}

async function refreshPendingDevices() {
  if (!userStore.isLoggedIn) return
  try {
    const response = await deviceApi.list()
    const list = Array.isArray(response?.data) ? response.data : (Array.isArray(response) ? response : [])
    pendingDeviceCount.value = countPendingDevices(list)
  } catch {
    // 静默探查：不打扰项目空间使用
  }
}

onMounted(() => {
  void refreshPendingDevices()
})
</script>

<style scoped>
.user-panel {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 10px 14px;
  border-top: 1px solid var(--theme-border);
  background: var(--theme-surface-muted);
  flex-shrink: 0;
  min-width: 0;
  gap: 8px;
}

.user-info {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  flex: 1;
}

.user-name {
  font-size: 13px;
  font-weight: 500;
  color: var(--theme-text);
  white-space: nowrap;
  word-break: keep-all;
  overflow: hidden;
  text-overflow: ellipsis;
  max-width: 100%;
}

.user-actions {
  display: flex;
  align-items: center;
  gap: 4px;
  flex-shrink: 0;
  white-space: nowrap;
  word-break: keep-all;
}

.user-device-btn {
  font-size: 13px;
  color: var(--theme-text-muted);
}
.user-device-btn:hover {
  color: var(--theme-accent);
}
.user-device-badge {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 15px;
  height: 15px;
  margin-left: 4px;
  padding: 0 4px;
  border-radius: 999px;
  background: var(--theme-warning);
  color: var(--theme-accent-contrast);
  font-size: 10px;
  font-weight: 700;
  line-height: 1;
}

:global(html[data-theme="dark"] .user-panel) {
  background: #181b24;
  border-top-color: #2e3547;
}

:global(html[data-theme="dark"] .user-name) {
  color: #edf1fb;
}

@media (max-width: 768px) {
  .user-panel {
    padding-bottom: calc(10px + env(safe-area-inset-bottom, 0px));
  }
}
</style>
