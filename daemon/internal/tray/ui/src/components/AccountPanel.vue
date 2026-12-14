<script setup>
// 设置页云端账号卡片：已登录时展示圆形本地头像与账号详情，未登录时复用 AccountAuthForm。
// 所有账号请求走本机 daemon 代理，页面只接收脱敏后的状态摘要，绝不持有或展示 JWT token。
import { computed, ref } from 'vue'
import AccountAuthForm from './AccountAuthForm.vue'
import AppIcon from './icons/AppIcon.vue'
import { formatClock } from '../composables/labels.js'
import {
  accountAvatarUrl,
  accountInitial,
  clearAccountAvatar,
  logoutAccount,
  uiAccount,
  uploadAccountAvatar,
} from '../composables/useAccount.js'
import { sessionUnavailableReason } from '../composables/useSession.js'

const props = defineProps({
  snapshot: { type: Object, default: null },
})

const fileInputRef = ref(null)
const settingsReason = computed(() => sessionUnavailableReason('settings'))
const defaultServerUrl = computed(
  () => (props.snapshot && props.snapshot.serverUrl) || uiAccount.defaultServerUrl || '',
)

const accountBadge = computed(() => {
  if (!uiAccount.loggedIn) return '未登录'
  const who = uiAccount.displayName || uiAccount.username
  return who ? `已登录 · ${who}` : '已登录'
})

const expiryText = computed(() => {
  if (!uiAccount.expiresAt) return '—'
  const d = new Date(uiAccount.expiresAt)
  if (Number.isNaN(d.getTime())) return uiAccount.expiresAt
  return `${d.toLocaleDateString()} ${formatClock(uiAccount.expiresAt)}`
})

const triggerPickAvatar = () => {
  if (fileInputRef.value) {
    fileInputRef.value.value = ''
    fileInputRef.value.click()
  }
}

const onPickAvatarFile = async (event) => {
  const file = event.target && event.target.files && event.target.files[0]
  if (file) await uploadAccountAvatar(file)
}
</script>

<template>
  <section class="card">
    <div class="card-head">
      <h2 class="card-title"><AppIcon name="user" /><span>云端账号</span></h2>
      <span class="tag-pill">{{ accountBadge }}</span>
    </div>

    <template v-if="uiAccount.loggedIn">
      <div class="account-profile-hero">
        <input
          ref="fileInputRef"
          class="visually-hidden"
          type="file"
          accept="image/png,image/jpeg,image/webp"
          @change="onPickAvatarFile"
        />
        <button
          type="button"
          class="account-avatar-picker"
          title="点击设置本地头像"
          aria-label="设置本地头像"
          :disabled="Boolean(settingsReason) || uiAccount.avatarSubmitting"
          @click="triggerPickAvatar"
        >
          <span class="account-avatar-inner">
            <img v-if="accountAvatarUrl" class="account-avatar-img" :src="accountAvatarUrl" alt="账户头像" />
            <span v-else class="account-avatar-letter">{{ accountInitial || '?' }}</span>
          </span>
          <span class="account-avatar-cam" aria-hidden="true"><AppIcon name="camera" /></span>
        </button>

        <div class="account-profile-info">
          <div class="account-profile-title">
            <span class="account-profile-name">{{ uiAccount.displayName || uiAccount.username }}</span>
            <span class="account-status-pill"><AppIcon name="checkCircle" /> 已登录</span>
          </div>
          <div class="account-profile-hint">本地头像仅保存在本机界面使用，云端不包含头像字段。</div>
          <div class="auth-pill-actions">
            <button
              type="button"
              class="auth-pill-btn"
              :disabled="Boolean(settingsReason) || uiAccount.avatarSubmitting"
              @click="triggerPickAvatar"
            >
              {{ uiAccount.avatarSubmitting ? '处理中…' : '设置本地头像' }}
            </button>
            <button
              v-if="uiAccount.hasAvatar"
              type="button"
              class="auth-pill-btn"
              :disabled="Boolean(settingsReason) || uiAccount.avatarSubmitting"
              @click="clearAccountAvatar"
            >
              恢复默认
            </button>
          </div>
        </div>
      </div>

      <div class="meta-grid">
        <div class="meta-item">
          <span class="meta-label">登录账号</span>
          <span class="meta-value">已登录 · {{ uiAccount.username }}</span>
        </div>
        <div class="meta-item">
          <span class="meta-label">显示名称</span>
          <span class="meta-value">{{ uiAccount.displayName || '—' }}</span>
        </div>
        <div class="meta-item">
          <span class="meta-label">用户 ID</span>
          <span class="meta-value mono">{{ uiAccount.userId || '—' }}</span>
        </div>
        <div class="meta-item">
          <span class="meta-label">服务器地址</span>
          <span class="meta-value mono">{{ uiAccount.serverUrl || '—' }}</span>
        </div>
        <div v-if="uiAccount.expiresAt" class="meta-item">
          <span class="meta-label">令牌有效期</span>
          <span class="meta-value mono">{{ expiryText }}</span>
        </div>
      </div>

      <div class="action-bar">
        <button
          type="button"
          class="btn is-danger"
          :disabled="Boolean(settingsReason) || uiAccount.submitting"
          @click="logoutAccount"
        >
          {{ uiAccount.submitting ? '正在退出…' : '退出登录' }}
        </button>
        <span class="action-note">退出仅清除本机凭据，不会吊销网页端既有会话。</span>
      </div>

      <div
        v-if="uiAccount.feedback && uiAccount.feedback.message"
        class="feedback"
        :class="{ 'is-danger': uiAccount.feedback.kind === 'danger', 'is-info': uiAccount.feedback.kind === 'info' }"
      >
        {{ uiAccount.feedback.message }}
      </div>
    </template>

    <AccountAuthForm v-else :default-server-url="defaultServerUrl" compact />
  </section>
</template>
