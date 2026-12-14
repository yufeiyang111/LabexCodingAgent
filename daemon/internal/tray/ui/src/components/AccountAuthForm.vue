<script setup>
// 对齐 Web 端（Auth.vue + LoginForm.vue + OAuthButtons.vue）的桌面端登录 / 注册表单：
// 默认免填服务端地址、包含前导图标/密码显隐开关/邀请码自适应与第三方 GitHub/Google 登录入口。
import { computed, onMounted, ref, watch } from 'vue'
import AppIcon from './icons/AppIcon.vue'
import BrandMark from './icons/BrandMark.vue'
import OAuthProviderIcon from './icons/OAuthProviderIcon.vue'
import {
  clearAccountFeedback,
  fetchCaptcha,
  loginAccount,
  registerAccount,
  uiAccount,
} from '../composables/useAccount.js'
import {
  cancelOAuthLogin,
  loadAuthConfig,
  startOAuthLogin,
  uiAuthConfig,
  uiOAuthFlow,
} from '../composables/useAccountOAuth.js'
import { sessionUnavailableReason } from '../composables/useSession.js'

const props = defineProps({
  initialMode: { type: String, default: 'login' },
  defaultServerUrl: { type: String, default: '' },
  compact: { type: Boolean, default: false },
})

const emit = defineEmits(['authenticated'])

const mode = ref(props.initialMode === 'register' ? 'register' : 'login')
const showServerField = ref(false)
const showPassword = ref(false)
const showConfirmPassword = ref(false)
const customServerUrl = ref('')
const inviteCode = ref('')
const username = ref('')
const displayName = ref('')
const email = ref('')
const password = ref('')
const confirmPassword = ref('')
const captchaCode = ref('')
const localError = ref('')

const settingsReason = computed(() => sessionUnavailableReason('settings'))
const effectiveServerUrl = computed(
  () => customServerUrl.value.trim() || props.defaultServerUrl || uiAccount.defaultServerUrl || uiAuthConfig.serverUrl || '',
)
const oauthProviders = computed(() => {
  if (uiAuthConfig.loaded && !uiAuthConfig.error) return uiAuthConfig.oauthProviders
  return ['github', 'google']
})
const inviteEnabled = computed(() => Boolean(uiAuthConfig.inviteCodeEnabled))

const canSubmit = computed(() => {
  if (settingsReason.value || uiAccount.submitting || uiOAuthFlow.pending) return false
  if (mode.value === 'register' && inviteEnabled.value && !inviteCode.value.trim()) return false
  if (!username.value.trim() || !password.value) return false
  if (mode.value === 'register' && !confirmPassword.value) return false
  if (uiAccount.captcha && !captchaCode.value.trim()) return false
  return true
})

watch(
  () => props.initialMode,
  (next) => {
    mode.value = next === 'register' ? 'register' : 'login'
    localError.value = ''
    captchaCode.value = ''
  },
)

onMounted(() => {
  if (!settingsReason.value) loadAuthConfig(effectiveServerUrl.value)
})

const switchMode = (next) => {
  if (mode.value === next) return
  mode.value = next
  localError.value = ''
  confirmPassword.value = ''
  captchaCode.value = ''
  clearAccountFeedback()
}

const onRefreshCaptcha = () => {
  captchaCode.value = ''
  fetchCaptcha(effectiveServerUrl.value, mode.value)
}

const onServerBlur = () => {
  if (!settingsReason.value && customServerUrl.value.trim()) {
    loadAuthConfig(customServerUrl.value.trim())
  }
}

const onOAuthClick = async (provider) => {
  localError.value = ''
  await startOAuthLogin(provider, customServerUrl.value.trim(), {
    onSuccess: () => emit('authenticated'),
  })
}

const onSubmit = async () => {
  localError.value = ''
  if (!canSubmit.value) return
  if (mode.value === 'register' && password.value !== confirmPassword.value) {
    localError.value = '两次输入的密码不一致'
    return
  }
  const payload = { username: username.value.trim(), password: password.value }
  if (customServerUrl.value.trim()) payload.serverUrl = customServerUrl.value.trim()
  if (uiAccount.captcha) {
    payload.captchaId = uiAccount.captcha.captchaId
    payload.captchaCode = captchaCode.value.trim()
  }
  const ok =
    mode.value === 'register'
      ? await registerAccount({
          ...payload,
          displayName: displayName.value.trim(),
          email: email.value.trim(),
          inviteCode: inviteEnabled.value ? inviteCode.value.trim() : '',
        })
      : await loginAccount(payload)
  if (ok) {
    password.value = ''
    confirmPassword.value = ''
    captchaCode.value = ''
    inviteCode.value = ''
    emit('authenticated')
  }
}
</script>

<template>
  <div class="auth-box" :class="{ 'is-compact': props.compact }">
    <div v-if="!props.compact" class="auth-hero">
      <div class="auth-hero-brand">
        <BrandMark :size="30" />
        <span class="auth-hero-pill">LabexAgent 桌面端</span>
      </div>
      <h3 class="auth-hero-title">
        {{ mode === 'login' ? '登录桌面客户端' : inviteEnabled ? '凭邀请码注册账号' : '注册桌面账号' }}
      </h3>
      <p class="auth-hero-sub">
        {{
          mode === 'login'
            ? '关联云端账号后即可同步设备状态，并将远程项目直接拉取到本地工作区。'
            : '注册账号后凭据将加密存放在系统凭据库，与网页端共用同一账号体系。'
        }}
      </p>
    </div>

    <div class="auth-seg-tabs" role="tablist" aria-label="账号认证方式">
      <button type="button" class="auth-seg-tab" :class="{ 'is-active': mode === 'login' }" role="tab" :aria-selected="mode === 'login'" @click="switchMode('login')">
        登录账号
      </button>
      <button type="button" class="auth-seg-tab" :class="{ 'is-active': mode === 'register' }" role="tab" :aria-selected="mode === 'register'" @click="switchMode('register')">
        {{ inviteEnabled ? '邀请码注册' : '注册账号' }}
      </button>
    </div>

    <div v-if="uiAccount.lastVerifyError" class="auth-feedback-bar is-danger">{{ uiAccount.lastVerifyError }}</div>
    <div v-if="localError" class="auth-feedback-bar is-danger">{{ localError }}</div>
    <div v-else-if="uiAccount.feedback && uiAccount.feedback.message" class="auth-feedback-bar" :class="{ 'is-danger': uiAccount.feedback.kind === 'danger' }">
      {{ uiAccount.feedback.message }}
    </div>

    <form class="auth-form-grid" @submit.prevent="onSubmit">
      <div v-if="mode === 'register' && inviteEnabled" class="auth-field">
        <label class="auth-field-label" :for="props.compact ? 'acc-panel-inv' : 'acc-modal-inv'">专属邀请码</label>
        <div class="auth-input-wrap">
          <span class="auth-input-icon"><AppIcon name="key" /></span>
          <input :id="props.compact ? 'acc-panel-inv' : 'acc-modal-inv'" v-model="inviteCode" class="auth-input-control" type="text" placeholder="请输入管理员分发的邀请码" autocomplete="off" :disabled="Boolean(settingsReason)" />
        </div>
      </div>

      <div class="auth-field">
        <label class="auth-field-label" :for="props.compact ? 'acc-panel-user' : 'acc-modal-user'">用户名</label>
        <div class="auth-input-wrap">
          <span class="auth-input-icon"><AppIcon name="user" /></span>
          <input :id="props.compact ? 'acc-panel-user' : 'acc-modal-user'" v-model="username" class="auth-input-control" type="text" placeholder="3-32 位字母、数字、._-" autocomplete="username" :disabled="Boolean(settingsReason)" />
        </div>
      </div>

      <template v-if="mode === 'register'">
        <div v-if="!inviteEnabled" class="auth-field">
          <label class="auth-field-label" :for="props.compact ? 'acc-panel-email' : 'acc-modal-email'">
            <span>邮箱</span><span class="auth-field-opt">选填</span>
          </label>
          <div class="auth-input-wrap">
            <span class="auth-input-icon"><AppIcon name="mail" /></span>
            <input :id="props.compact ? 'acc-panel-email' : 'acc-modal-email'" v-model="email" class="auth-input-control" type="email" placeholder="name@example.com" autocomplete="email" :disabled="Boolean(settingsReason)" />
          </div>
        </div>
        <div class="auth-field">
          <label class="auth-field-label" :for="props.compact ? 'acc-panel-display' : 'acc-modal-display'">
            <span>显示名称</span><span class="auth-field-opt">选填</span>
          </label>
          <div class="auth-input-wrap">
            <span class="auth-input-icon"><AppIcon name="badge" /></span>
            <input :id="props.compact ? 'acc-panel-display' : 'acc-modal-display'" v-model="displayName" class="auth-input-control" type="text" placeholder="在客户端与云端展示的名称" autocomplete="nickname" :disabled="Boolean(settingsReason)" />
          </div>
        </div>
      </template>

      <div class="auth-field">
        <label class="auth-field-label" :for="props.compact ? 'acc-panel-pass' : 'acc-modal-pass'">密码</label>
        <div class="auth-input-wrap">
          <span class="auth-input-icon"><AppIcon name="lock" /></span>
          <input :id="props.compact ? 'acc-panel-pass' : 'acc-modal-pass'" v-model="password" class="auth-input-control" :type="showPassword ? 'text' : 'password'" :placeholder="mode === 'register' ? '至少 6 位字符' : '请输入密码'" :autocomplete="mode === 'register' ? 'new-password' : 'current-password'" :disabled="Boolean(settingsReason)" />
          <button type="button" class="auth-input-eye" :aria-label="showPassword ? '隐藏密码' : '显示密码'" @click="showPassword = !showPassword">
            <AppIcon :name="showPassword ? 'eyeOff' : 'eye'" />
          </button>
        </div>
      </div>

      <div v-if="mode === 'register'" class="auth-field">
        <label class="auth-field-label" :for="props.compact ? 'acc-panel-confirm' : 'acc-modal-confirm'">确认密码</label>
        <div class="auth-input-wrap">
          <span class="auth-input-icon"><AppIcon name="lock" /></span>
          <input :id="props.compact ? 'acc-panel-confirm' : 'acc-modal-confirm'" v-model="confirmPassword" class="auth-input-control" :type="showConfirmPassword ? 'text' : 'password'" placeholder="请再次输入密码" autocomplete="new-password" :disabled="Boolean(settingsReason)" />
          <button type="button" class="auth-input-eye" :aria-label="showConfirmPassword ? '隐藏确认密码' : '显示确认密码'" @click="showConfirmPassword = !showConfirmPassword">
            <AppIcon :name="showConfirmPassword ? 'eyeOff' : 'eye'" />
          </button>
        </div>
      </div>

      <div v-if="uiAccount.captcha" class="auth-field">
        <label class="auth-field-label" :for="props.compact ? 'acc-panel-cap' : 'acc-modal-cap'">图形验证码</label>
        <div class="auth-captcha-row">
          <div class="auth-input-wrap" style="flex: 1">
            <span class="auth-input-icon"><AppIcon name="shield" /></span>
            <input :id="props.compact ? 'acc-panel-cap' : 'acc-modal-cap'" v-model="captchaCode" class="auth-input-control" type="text" placeholder="输入图中字符" autocomplete="off" :disabled="Boolean(settingsReason)" />
          </div>
          <button type="button" class="auth-captcha-btn" :disabled="Boolean(settingsReason) || uiAccount.captchaLoading" aria-label="刷新图形验证码" @click="onRefreshCaptcha">
            <img v-if="uiAccount.captcha.imageUrl" :src="uiAccount.captcha.imageUrl" alt="图形验证码" />
            <span v-else>{{ uiAccount.captchaLoading ? '加载中…' : '换一张' }}</span>
          </button>
        </div>
      </div>

      <div v-if="showServerField" class="auth-field">
        <label class="auth-field-label" :for="props.compact ? 'acc-panel-srv' : 'acc-modal-srv'">
          <span>云端服务地址</span><span class="auth-field-opt">选填</span>
        </label>
        <div class="auth-input-wrap">
          <span class="auth-input-icon"><AppIcon name="server" /></span>
          <input :id="props.compact ? 'acc-panel-srv' : 'acc-modal-srv'" v-model="customServerUrl" class="auth-input-control" type="text" :placeholder="effectiveServerUrl || '留空则连接默认云端服务'" autocomplete="off" :disabled="Boolean(settingsReason)" @blur="onServerBlur" />
        </div>
      </div>

      <button type="submit" class="auth-submit-btn" :disabled="!canSubmit">
        {{ uiAccount.submitting ? '正在处理…' : mode === 'register' ? (inviteEnabled ? '验证邀请码并注册' : '注册并登录') : '立即登录' }}
      </button>
    </form>

    <section v-if="oauthProviders.length > 0" class="auth-oauth" aria-label="第三方登录">
      <div class="auth-oauth-divider"><span />或使用第三方账号登录<span /></div>
      <div class="auth-oauth-grid">
        <button
          v-for="provider in oauthProviders"
          :key="provider"
          type="button"
          class="auth-oauth-btn"
          :disabled="Boolean(settingsReason) || uiAccount.submitting || uiOAuthFlow.pending"
          @click="onOAuthClick(provider)"
        >
          <OAuthProviderIcon :provider="provider" />
          <span>{{ provider === 'github' ? 'GitHub 登录' : provider === 'google' ? 'Google 登录' : `${provider} 登录` }}</span>
        </button>
      </div>
      <div v-if="uiOAuthFlow.pending" class="auth-oauth-pending">
        <span>{{ uiOAuthFlow.message }}</span>
        <button type="button" class="auth-pill-btn" @click="cancelOAuthLogin">取消</button>
      </div>
    </section>

    <div class="auth-footer-meta">
      <span class="mono">{{ effectiveServerUrl || '默认云端' }}</span>
      <button type="button" class="auth-link-btn" @click="showServerField = !showServerField">
        {{ showServerField ? '收起服务地址' : '切换服务地址' }}
      </button>
    </div>
    <div v-if="settingsReason" class="auth-feedback-bar is-danger" style="margin-top: 10px">{{ settingsReason }}</div>
  </div>
</template>
