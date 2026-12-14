<script setup>
// 通用确认弹窗：用于还原文件等不可撤销操作（无圆角、1px 边框、有文字的按钮不加图标）。
import { nextTick, ref, watch } from 'vue'
import AppIcon from './icons/AppIcon.vue'
import { acceptConfirm, cancelConfirm, confirmDialog } from '../composables/useMenuActions.js'

const dialogRef = ref(null)

watch(
  () => confirmDialog.open,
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
    cancelConfirm()
  } else if (event.key === 'Enter') {
    event.preventDefault()
    acceptConfirm()
  }
}
</script>

<template>
  <div v-if="confirmDialog.open" class="vsc-dialog-backdrop" @mousedown.self="cancelConfirm">
    <div
      ref="dialogRef"
      class="vsc-dialog"
      role="dialog"
      :aria-label="confirmDialog.title || '确认操作'"
      tabindex="-1"
      @keydown="onKeydown"
    >
      <div class="vsc-dlg-head">
        <div class="vsc-dlg-title">{{ confirmDialog.title }}</div>
        <button type="button" class="vsc-dlg-close" aria-label="关闭" @click="cancelConfirm">
          <AppIcon name="close" />
        </button>
      </div>
      <div class="vsc-confirm-msg">{{ confirmDialog.message }}</div>
      <div class="vsc-dialog-actions">
        <button type="button" class="vsc-dlg-btn vsc-dlg-btn-ghost" @click="cancelConfirm">
          取消
        </button>
        <button
          type="button"
          class="vsc-dlg-btn"
          :class="confirmDialog.danger ? 'vsc-dlg-btn-danger' : 'vsc-dlg-btn-primary'"
          @click="acceptConfirm"
        >
          {{ confirmDialog.confirmLabel }}
        </button>
      </div>
    </div>
  </div>
</template>
