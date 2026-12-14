<script setup>
// 编辑器状态项：光标行列、缩进、编码、语言模式（仅当前标签会话内有效）、文件大小、脏标记与保存提示。
//
// 由 WorkbenchView Teleport 进 App.vue 的通栏状态栏右侧。
import { nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import { formatBytes } from '../composables/labels.js'
import { LANGUAGE_OPTIONS, languageLabel } from '../composables/languages.js'
import { currentZoom } from '../composables/uiZoom.js'

const props = defineProps({
  cursor: { type: Object, default: () => ({ line: 1, column: 1 }) },
  size: { type: Number, default: 0 },
  dirty: { type: Boolean, default: false },
  saveError: { type: Boolean, default: false },
  largeFile: { type: Boolean, default: false },
  message: { type: String, default: '' },
  indentLabel: { type: String, default: '' },
  language: { type: String, default: '' },
})

const emit = defineEmits(['goto-line', 'cycle-indent', 'change-language'])

const editing = ref(false)
const draft = ref('')
const inputEl = ref(null)

const langOpen = ref(false)
const langBtn = ref(null)
const langMenu = ref(null)
const pickerStyle = ref({})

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

const toggleLanguageMenu = () => {
  langOpen.value = !langOpen.value
  if (!langOpen.value || !langBtn.value) return
  const rect = langBtn.value.getBoundingClientRect()
  const zoom = currentZoom()
  const width = 220
  const left = Math.max(8, (rect.right / zoom) - width)
  const bottom = Math.max(22, (window.innerHeight - rect.top) / zoom)
  pickerStyle.value = { left: `${left}px`, bottom: `${bottom}px` }
}

const pickLanguage = (id) => {
  langOpen.value = false
  emit('change-language', id)
}

const onDocMouseDown = (event) => {
  if (!langOpen.value) return
  if (langMenu.value && langMenu.value.contains(event.target)) return
  if (langBtn.value && langBtn.value.contains(event.target)) return
  langOpen.value = false
}

const onWindowKeydown = (event) => {
  if (langOpen.value && event.key === 'Escape') {
    event.preventDefault()
    event.stopPropagation()
    langOpen.value = false
  }
}

onMounted(() => {
  document.addEventListener('mousedown', onDocMouseDown)
  window.addEventListener('keydown', onWindowKeydown, true)
})

onBeforeUnmount(() => {
  document.removeEventListener('mousedown', onDocMouseDown)
  window.removeEventListener('keydown', onWindowKeydown, true)
})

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
    <div v-if="props.language" class="wb-lang-wrap">
      <button
        ref="langBtn"
        type="button"
        class="wb-status-item wb-status-clickable"
        title="点击切换语言模式（仅当前会话有效，关闭标签即失效）"
        :aria-expanded="langOpen ? 'true' : 'false'"
        @click="toggleLanguageMenu"
      >
        {{ languageLabel(props.language) }}
      </button>
      <div
        v-if="langOpen"
        ref="langMenu"
        class="wb-lang-picker"
        :style="pickerStyle"
        role="listbox"
        aria-label="选择语言模式"
      >
        <div class="wb-lang-note">仅本次会话覆盖当前标签，关闭标签即失效</div>
        <button
          v-for="item in LANGUAGE_OPTIONS"
          :key="item.id"
          type="button"
          class="wb-lang-item"
          :class="{ 'is-active': item.id === props.language }"
          role="option"
          :aria-selected="item.id === props.language ? 'true' : 'false'"
          @click="pickLanguage(item.id)"
        >
          <span>{{ item.label }}</span>
          <span class="wb-lang-id mono">{{ item.id }}</span>
        </button>
      </div>
    </div>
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
