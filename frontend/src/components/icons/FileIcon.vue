<template>
  <span class="fi" :class="{ 'fi-selected': selected }" :style="placeholderStyle">
    <svg
      v-if="kind === 'folder'"
      :width="size"
      :height="size"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      stroke-width="2"
      stroke-linecap="round"
      stroke-linejoin="round"
    >
      <path v-if="open" d="M13 3h5a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V7a2 2 0 0 1 2-2h3l2 2h6"/>
      <path v-else d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z"/>
    </svg>
    <component v-else-if="iconComponent" :is="iconComponent" :width="size" :height="size" />
  </span>
</template>

<script setup>
import { computed, onMounted } from 'vue'
import { fileIconForRef, loadFileIcons } from './fileIconLoader'

const props = defineProps({
  name: { type: String, default: '' },
  kind: { type: String, default: '' },
  selected: { type: Boolean, default: false },
  open: { type: Boolean, default: false },
  size: { type: [Number, String], default: 14 }
})

// 图标表（54 个内联 SVG，约 44 KB gzip）按需加载：首个文件行挂载时才拉取。
// 加载完成前保留同尺寸空位，避免图标到达时把整棵树挤动。
const iconComponent = computed(() => {
  const resolve = fileIconForRef.value
  return resolve ? resolve(props.name) : null
})

const placeholderStyle = computed(() => {
  if (props.kind === 'folder' || iconComponent.value) return undefined
  const edge = typeof props.size === 'number' ? `${props.size}px` : props.size
  return { width: edge, height: edge }
})

onMounted(() => {
  if (props.kind !== 'folder') void loadFileIcons()
})
</script>

<style scoped>
.fi {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  line-height: 0;
  color: #9ca3af;
  transition: color 0.15s ease;
}
.fi.fi-selected {
  color: #6366f1;
}
</style>
