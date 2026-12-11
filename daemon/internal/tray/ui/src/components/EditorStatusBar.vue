<script setup>
// 编辑器状态项：光标行列、编码、文件大小、脏标记与最近一次保存提示。
//
// 由 WorkbenchView Teleport 进 App.vue 的通栏状态栏右侧，不是工作台页自己的底栏。
import { formatBytes } from '../composables/labels.js'

const props = defineProps({
  cursor: { type: Object, default: () => ({ line: 1, column: 1 }) },
  size: { type: Number, default: 0 },
  dirty: { type: Boolean, default: false },
  saveError: { type: Boolean, default: false },
  largeFile: { type: Boolean, default: false },
  message: { type: String, default: '' },
})
</script>

<template>
  <div class="wb-status">
    <span class="wb-status-item mono">行 {{ props.cursor.line }}，列 {{ props.cursor.column }}</span>
    <span class="wb-status-item">UTF-8</span>
    <span class="wb-status-item mono">{{ formatBytes(props.size) }}</span>
    <span
      class="wb-status-item"
      :class="{ 'is-dirty': props.dirty, 'is-error': props.saveError }"
    >
      {{ props.saveError ? '保存失败' : props.dirty ? '● 未保存' : '已保存' }}
    </span>
    <span v-if="props.largeFile" class="wb-status-item is-warn" title="Monaco 对超过 20 MB 或 30 万行的文件关闭语法着色与代码折叠；文件仍可编辑并保存">
      大文件 · 已关闭语法着色
    </span>
    <span class="wb-status-message">{{ props.message }}</span>
  </div>
</template>
