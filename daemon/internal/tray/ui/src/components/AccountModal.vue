<script setup>
// 左下角账户详情与认证模态框：柔和圆角浮层；已登录展示头像设定与详情卡，未登录展示 Web 风格表单。
import { computed, nextTick, ref, watch } from 'vue'
import AccountAuthForm from './AccountAuthForm.vue'
import AppIcon from './icons/AppIcon.vue'
import BrandMark from './icons/BrandMark.vue'
import { formatClock } from '../composables/labels.js'
import {
  accountAvatarUrl,
  accountInitial,
  clearAccountAvatar,
  closeAccountModal,
  logoutAccount,
  uiAccount,
  uploadAccountAvatar,
} from '../composables/useAccount.js'
import { uiState } from '../composables/useDesktopState.js'
import { sessionUnavailableReason } from '../composables/useSession.js'

const dialogRef = ref(null)
const fileInputRef = ref(null)

const settingsReason = computed(() => sessionUnavailableReason('settings'))
const defaultServerUrl = computed(
  () => (uiState.snapshot && uiState.snapshot.serverUrl) || uiAccount.defaultServerUrl || '',
)

const expiryText = computed(() => {
  if (!uiAccount.expiresAt) return '—'
  const d = new Date(uiAccount.expiresAt)
  if (Number.isNaN(d.getTime())) return uiAccount.expiresAt
  return `${d.toLocaleDateString()} ${formatClock(uiAccount.expiresAt)}`
})

watch(
  () => uiAccount.modalOpen,
  (open) => {
    if (!open) return
    nextTick(() => {
      if (dialogRef.value) dialogRef.value.focus()
    })
  },
)

const onKeydown = (event) => {
  if (event.key === 'Escape') {
    event.preventDefault()
    event.stopPropagation()
    closeAccountModal()
  }
}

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
  <div v-if="uiAccount.modalOpen" class="auth-modal-backdrop" @mousedown.self="closeAccountModal">
    <div
      ref="dialogRef"
      class="auth-dialog"
      role="dialog"
      :aria-label="uiAccount.loggedIn ? '账户详情' : '登录或注册'"
      tabindex="-1"
      @keydown="onKeydown"
    >
      <button type="button" class="auth-dialog-close" aria-label="关闭" @click="closeAccountModal">
        <AppIcon name="close" />
      </button>

      <template v-if="uiAccount.loggedIn">
        <div class="account-profile-head">
          <BrandMark :size="22" />
          <span>LabexAgent 账户档案</span>
        </div>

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
            <div class="account-profile-hint">本地头像仅保存在本机使用，云端不包含头像字段。</div>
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

        <div
          v-if="uiAccount.feedback && uiAccount.feedback.message"
          class="auth-feedback-bar"
          :class="{ 'is-danger': uiAccount.feedback.kind === 'danger' }"
        >
          {{ uiAccount.feedback.message }}
        </div>

        <div class="account-detail-card">
          <div class="account-detail-row">
            <span class="account-detail-label"><AppIcon name="user" /> 登录账号</span>
            <span class="account-detail-val">已登录 · {{ uiAccount.username }}</span>
          </div>
          <div class="account-detail-row">
            <span class="account-detail-label"><AppIcon name="badge" /> 显示名称</span>
            <span class="account-detail-val">{{ uiAccount.displayName || '—' }}</span>
          </div>
          <div class="account-detail-row">
            <span class="account-detail-label"><AppIcon name="shield" /> 用户 ID</span>
            <span class="account-detail-val mono">{{ uiAccount.userId || '—' }}</span>
          </div>
          <div class="account-detail-row">
            <span class="account-detail-label"><AppIcon name="server" /> 服务器地址</span>
            <span class="account-detail-val mono">{{ uiAccount.serverUrl || '—' }}</span>
          </div>
          <div v-if="uiAccount.expiresAt" class="account-detail-row">
            <span class="account-detail-label"><AppIcon name="clock" /> 令牌有效期</span>
            <span class="account-detail-val mono">{{ expiryText }}</span>
          </div>
        </div>

        <div class="auth-pill-actions" style="justify-content: space-between">
          <span class="account-profile-hint">退出仅清除本机凭据，不影响网页端既有会话。</span>
          <button
            type="button"
            class="auth-pill-btn is-danger"
            :disabled="Boolean(settingsReason) || uiAccount.submitting"
            @click="logoutAccount"
          >
            {{ uiAccount.submitting ? '正在退出…' : '退出登录' }}
          </button>
        </div>
      </template>

      <AccountAuthForm
        v-else
        :initial-mode="uiAccount.modalMode"
        :default-server-url="defaultServerUrl"
        @authenticated="closeAccountModal"
      />
    </div>
  </div>
</template>
