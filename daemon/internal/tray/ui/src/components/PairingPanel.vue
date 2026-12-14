<script setup>
// 配对与解除配对。
//
// 配对码原样交给后端：去连字符、转大写与 8 位校验都在 PairingClient.Pair 里，
// 这里只做输入与错误展示，不重复实现规范化。
import { computed, ref } from 'vue'
import AppIcon from './icons/AppIcon.vue'
import { sessionUnavailableReason } from '../composables/useSession.js'
import {
  cancelUnpairConfirm,
  openUnpairConfirm,
  pairDevice,
  uiSettings,
  unpairDevice,
} from '../composables/useSettings.js'

const props = defineProps({
  snapshot: { type: Object, default: null },
})

const serverUrl = ref('')
const code = ref('')

const paired = computed(() =>
  Boolean(props.snapshot && props.snapshot.pairedKnown && props.snapshot.paired),
)
const pairReason = computed(() => sessionUnavailableReason('pair'))
const canPair = computed(
  () =>
    !pairReason.value &&
    !uiSettings.pairSubmitting &&
    serverUrl.value !== '' &&
    code.value !== '',
)

const submitPair = async () => {
  if (!canPair.value) return
  await pairDevice(serverUrl.value, code.value)
  if (uiSettings.pairFeedback && uiSettings.pairFeedback.kind === 'info') {
    serverUrl.value = ''
    code.value = ''
  }
}

const feedbackClass = (feedback) => ({
  'is-danger': feedback.kind === 'danger',
  'is-info': feedback.kind === 'info',
})
</script>

<template>
  <section class="card">
    <div class="card-head">
      <h2 class="card-title"><AppIcon name="plug" /><span>配对</span></h2>
      <span class="tag-pill">{{ paired ? '已配对' : '未配对' }}</span>
    </div>

    <div v-if="paired" class="meta-grid">
      <div class="meta-item">
        <span class="meta-label">设备名</span>
        <span class="meta-value">{{ snapshot.deviceName || '-' }}</span>
      </div>
      <div class="meta-item">
        <span class="meta-label">设备 ID</span>
        <span class="meta-value mono">{{ snapshot.deviceId || '-' }}</span>
      </div>
      <div class="meta-item">
        <span class="meta-label">服务端地址</span>
        <span class="meta-value mono">{{ snapshot.serverUrl || '-' }}</span>
      </div>
    </div>

    <div v-else class="field">
      <label class="field-label" for="pair-server">服务端地址</label>
      <input
        id="pair-server"
        v-model="serverUrl"
        class="field-input"
        type="text"
        placeholder="https://labex.example.com"
        autocomplete="off"
      />
      <label class="field-label" for="pair-code">配对码</label>
      <input
        id="pair-code"
        v-model="code"
        class="field-input"
        type="text"
        placeholder="网页设备管理页生成的 8 位配对码"
        autocomplete="off"
      />
      <span class="field-hint">配对码由服务端校验，连字符与大小写不需要手动处理。</span>
    </div>

    <div class="action-bar">
      <button
        v-if="!paired"
        type="button"
        class="btn is-primary"
        :disabled="!canPair"
        @click="submitPair"
      >
        {{ uiSettings.pairSubmitting ? '正在配对…' : '配对本机' }}
      </button>
      <button
        v-else
        type="button"
        class="btn is-danger"
        :disabled="Boolean(pairReason) || uiSettings.unpairSubmitting"
        @click="openUnpairConfirm"
      >
        解除配对
      </button>
      <span class="action-note">
        {{
          pairReason ||
            (paired
              ? '解除配对只删除本机凭据；服务端设备记录需在网页端吊销。'
              : '配对成功后本机凭据写入系统凭据库。')
        }}
      </span>
    </div>

    <div v-if="uiSettings.unpairConfirmOpen" class="confirm-panel">
      <p class="confirm-text">
        确认解除配对？本机凭据会被删除，后台同步将停止；服务端设备记录不会自动撤销。
      </p>
      <div class="action-bar">
        <button
          type="button"
          class="btn is-danger"
          :disabled="uiSettings.unpairSubmitting"
          @click="unpairDevice"
        >
          确认解除配对
        </button>
        <button
          type="button"
          class="btn"
          :disabled="uiSettings.unpairSubmitting"
          @click="cancelUnpairConfirm"
        >
          取消
        </button>
      </div>
    </div>

    <div
      v-if="uiSettings.pairFeedback && uiSettings.pairFeedback.message"
      class="feedback"
      :class="feedbackClass(uiSettings.pairFeedback)"
    >
      {{ uiSettings.pairFeedback.message }}
    </div>
    <div
      v-if="uiSettings.unpairFeedback && uiSettings.unpairFeedback.message"
      class="feedback"
      :class="feedbackClass(uiSettings.unpairFeedback)"
    >
      {{ uiSettings.unpairFeedback.message }}
    </div>
  </section>
</template>
