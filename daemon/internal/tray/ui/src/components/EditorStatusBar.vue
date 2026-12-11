<script setup>
// 编辑器状态项：光标行列、缩进、编码、文件大小、脏标记与最近一次保存提示。
//
// 由 WorkbenchView Teleport 进 App.vue 的通栏状态栏右侧，不是工作台页自己的底栏。
//
// 可点击项：行列 → 就地输入行号跳转；缩进 → 在 空格2 / 空格4 / Tab 之间循环。
// 编码保持只读展示：本轮不做转码。
import { nextTick, ref } from 'vue'
import { formatBytes } from '../composables/labels.js'

const props = defineProps({
  cursor: { type: Object, default: () => ({ line: 1, column: 1 }) },
  size: { type: Number, default: 0 },
  dirty: { type: Boolean, default: false },
  saveError: { type: Boolean, default: false },
  largeFile: { type: Boolean, default: false },
  message: { type: String, default: '' },
  indentLabel: { type: String, default: '' },
})

const emit = defineEmits(['goto-line', 'cycle-indent'])

const editing = ref(false)
const draft = ref('')
const inputEl = ref(null)

const startEdit = () => {
  editing.value = true
  draft.value = String(props.cursor.line)
  nextTick(() => {
    if (inputEl.value) inputEl.value.focus()
  })
}

const commit = () => {
  if (!editing.value) return
  editing.value = false
  const line = Number.parseInt(draft.value, 10)
  if (Number.isFinite(line) && line > 0) emit('goto-line', line)
}

const onKeydown = (event) => {
  if (event.key === 'Enter') {
    event.preventDefault()
    commit()
    return
  }
  if (event.key === 'Escape') {
    event.preventDefault()
    event.stopPropagation()
    editing.value = false
  }
}

// 菜单「转到 → 转到行…」复用这个输入：暴露 startEdit 给持有它的页面。
defineExpose({ startEdit })
</script>

<template>
  <div class="wb-status">
    <span v-if="editing" class="wb-status-item">
      <input
        ref="inputEl"
        class="wb-status-input"
        type="text"
        inputmode="numeric"
        autocomplete="off"
        :value="draft"
        @input="draft = $event.target.value"
        @keydown="onKeydown"
        @blur="commit"
      />
    </span>
    <button
      v-else
      type="button"
      class="wb-status-item wb-status-clickable mono"
      title="点击输入行号跳转"
      @click="startEdit"
    >
      行 {{ props.cursor.line }}，列 {{ props.cursor.column }}
    </button>
    <button
      v-if="props.indentLabel"
      type="button"
      class="wb-status-item wb-status-clickable"
      title="点击切换缩进"
      @click="emit('cycle-indent')"
    >
      {{ props.indentLabel }}
    </button>
    <span class="wb-status-item">UTF-8</span>
    <span class="wb-status-item mono">{{ formatBytes(props.size) }}</span>
    <span
      class="wb-status-item"
      :class="{ 'is-dirty': props.dirty, 'is-error': props.saveError }"
    >
      {{ props.saveError ? '保存失败' : props.dirty ? '● 未保存' : '已保存' }}
    </span>
    <span
      v-if="props.largeFile"
      class="wb-status-item is-warn"
      title="Monaco 对超过 20 MB 或 30 万行的文件关闭语法着色与代码折叠；文件仍可编辑并保存"
    >
      大文件 · 已关闭语法着色
    </span>
    <span class="wb-status-message">{{ props.message }}</span>
  </div>
</template>
