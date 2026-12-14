<script setup>
// 工作台编辑器空态：未选文件时的默认提示，或工作区不可用 / 空 / 目录不存在的引导卡。
import { computed } from 'vue'
import AppIcon from './icons/AppIcon.vue'

const props = defineProps({
  state: { type: Object, default: null },
})

const emit = defineEmits(['action'])

const emptyIcon = computed(() => {
  const kind = props.state && props.state.kind
  if (kind === 'missing') return 'warning'
  if (kind === 'unavailable') return 'shield'
  return 'folder'
})
</script>

<template>
  <div class="wb-empty">
    <template v-if="state">
      <span class="wb-empty-icon" :class="`is-${state.kind || 'empty'}`" aria-hidden="true">
        <AppIcon :name="emptyIcon" :size="36" />
      </span>
      <div class="wb-empty-title">{{ state.title }}</div>
      <div v-if="state.hint" class="wb-empty-hint">{{ state.hint }}</div>
      <button
        v-if="state.action"
        type="button"
        class="vsc-dlg-btn vsc-dlg-btn-primary wb-empty-action"
        @click="emit('action')"
      >
        {{ state.action }}
      </button>
    </template>
    <template v-else>
      <span class="wb-empty-icon" aria-hidden="true">
        <AppIcon name="file" :size="36" />
      </span>
      <div class="wb-empty-title">尚未打开文件</div>
      <div class="wb-empty-hint">Ctrl+P 快速打开 · 从左侧资源管理器选择文件</div>
    </template>
  </div>
</template>
