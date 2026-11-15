<template>
  <div class="user-panel">
    <div class="user-info">
      <span class="user-name">{{ displayName }}<template v-if="userStore.userInfo">，欢迎回来</template></span>
    </div>
    <div class="user-actions">
      <UserDetailButton />
      <LogoutButton />
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useUserStore } from '@/stores/user'
import UserDetailButton from './UserDetailButton.vue'
import LogoutButton from './LogoutButton.vue'

const userStore = useUserStore()

const displayName = computed(() => {
  const info = userStore.userInfo
  if (!info) return ''
  return info.displayName || info.username || '用户'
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
