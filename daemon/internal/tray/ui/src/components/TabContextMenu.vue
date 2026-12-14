<script setup>
// 标签右键菜单：复用 vscode-menu.css 的 .wb-menu 样式，不另造一套。
//
// 六项：关闭 / 关闭其他 / 关闭右侧 / 关闭全部 / 复制路径 / 在资源管理器中显示。
// 「关闭其他」只在标签多于 1 个时渲染；「关闭右侧」在当前是最后一个时不渲染。
import { onBeforeUnmount, onMounted, ref } from 'vue'

const props = defineProps({
  state: { type: Object, required: true },
  canCloseOthers: { type: Boolean, default: false },
  canCloseRight: { type: Boolean, default: false },
})

const emit = defineEmits([
  'close-tab',
  'close-others',
  'close-right',
  'close-all',
  'copy',
  'reveal',
  'close',
])

const rootEl = ref(null)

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
</script>

<template>
  <div
    v-if="props.state.open"
    ref="rootEl"
    class="wb-menu"
    role="menu"
    :style="{ left: `${props.state.x}px`, top: `${props.state.y}px` }"
  >
    <button type="button" class="wb-menu-item" role="menuitem" @click="emit('close-tab')">
      关闭
    </button>
    <button
      v-if="props.canCloseOthers"
      type="button"
      class="wb-menu-item"
      role="menuitem"
      @click="emit('close-others')"
    >
      关闭其他
    </button>
    <button
      v-if="props.canCloseRight"
      type="button"
      class="wb-menu-item"
      role="menuitem"
      @click="emit('close-right')"
    >
      关闭右侧
    </button>
    <button type="button" class="wb-menu-item" role="menuitem" @click="emit('close-all')">
      关闭全部
    </button>
    <div class="wb-menu-sep" role="separator"></div>
    <button type="button" class="wb-menu-item" role="menuitem" @click="emit('copy')">
      复制路径
    </button>
    <button type="button" class="wb-menu-item" role="menuitem" @click="emit('reveal')">
      在资源管理器中显示
    </button>
    <div v-if="props.state.error" class="wb-menu-error">{{ props.state.error }}</div>
  </div>
</template>
