<script setup>
// 文件树右键菜单：新建文件 / 新建文件夹 / 重命名 / 三种复制 / 在资源管理器中显示 / 折叠全部 / 删除。
//
// 菜单本体绝对定位、1px 边框、无圆角无阴影（与外壳一致）。删除用就地确认条，
// 不用 window.confirm——WebView2 里那个框很丑，而且会阻塞事件循环。
// Escape 由 WorkbenchView 的全局快捷键统一处理，这里只管点击外部关闭。
//
// 根目录（isRoot）上不渲染重命名与删除：对根做这两件事没有意义。
import { nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { COPY_MODES } from '../composables/useTreeContextMenu.js'

const props = defineProps({
  state: { type: Object, required: true },
})

const emit = defineEmits([
  'start',
  'cancel',
  'submit',
  'copy',
  'reveal',
  'collapse-all',
  'close',
])

const rootEl = ref(null)
const inputEl = ref(null)

const onDocMouseDown = (event) => {
  if (!props.state.open) return
  if (rootEl.value && rootEl.value.contains(event.target)) return
  emit('close')
}

onMounted(() => {
  document.addEventListener('mousedown', onDocMouseDown)
})

onBeforeUnmount(() => {
  document.removeEventListener('mousedown', onDocMouseDown)
})

// 进入需要输入的模式后把焦点放进输入框。
watch(
  () => props.state.mode,
  (mode) => {
    if (mode === 'newFile' || mode === 'newFolder' || mode === 'rename') {
      nextTick(() => {
        if (inputEl.value) inputEl.value.focus()
      })
    }
  },
)

const onInput = (event) => {
  props.state.draft = event.target.value
}

const onInputKeydown = (event) => {
  if (event.key === 'Enter') {
    event.preventDefault()
    emit('submit')
  }
}
</script>

<template>
  <div
    v-if="props.state.open"
    ref="rootEl"
    class="wb-menu"
    role="menu"
    :style="{ left: `${props.state.x}px`, top: `${props.state.y}px` }"
  >
    <template v-if="props.state.mode === ''">
      <button type="button" class="wb-menu-item" role="menuitem" @click="emit('start', 'newFile')">
        新建文件
      </button>
      <button type="button" class="wb-menu-item" role="menuitem" @click="emit('start', 'newFolder')">
        新建文件夹
      </button>
      <button
        v-if="!props.state.target || !props.state.target.isRoot"
        type="button"
        class="wb-menu-item"
        role="menuitem"
        @click="emit('start', 'rename')"
      >
        重命名
      </button>
      <button
        v-for="item in COPY_MODES"
        :key="item.mode"
        type="button"
        class="wb-menu-item"
        role="menuitem"
        @click="emit('copy', item.mode)"
      >
        {{ item.label }}
      </button>
      <button type="button" class="wb-menu-item" role="menuitem" @click="emit('reveal')">
        在资源管理器中显示
      </button>
      <div class="wb-menu-sep" role="separator"></div>
      <button type="button" class="wb-menu-item" role="menuitem" @click="emit('collapse-all')">
        折叠全部
      </button>
      <button
        v-if="!props.state.target || !props.state.target.isRoot"
        type="button"
        class="wb-menu-item is-danger"
        role="menuitem"
        @click="emit('start', 'delete')"
      >
        {{ props.state.selectedCount > 1 ? `删除 (${props.state.selectedCount} 项)` : '删除' }}
      </button>
    </template>

    <div v-else class="wb-menu-form">
      <span v-if="props.state.mode === 'delete'" class="wb-menu-confirm">
        确认删除 {{ props.state.target && props.state.target.name }}？
      </span>
      <input
        v-else
        ref="inputEl"
        class="wb-menu-input"
        type="text"
        :value="props.state.draft"
        autocomplete="off"
        @input="onInput"
        @keydown="onInputKeydown"
      />
      <div class="wb-menu-actions">
        <button type="button" class="wb-menu-item" :disabled="props.state.pending" @click="emit('submit')">
          {{ props.state.pending ? '处理中…' : '确认' }}
        </button>
        <button type="button" class="wb-menu-item" :disabled="props.state.pending" @click="emit('cancel')">
          取消
        </button>
      </div>
    </div>

    <div v-if="props.state.error" class="wb-menu-error">{{ props.state.error }}</div>
  </div>
</template>
