<script setup>
// 文件类型图标渲染器：16x16，stroke 用 currentColor，颜色由 fileIcons.js 按扩展名给。
//
// 与 AppIcon.vue 的差别只有两点：路径来自 fileIcons.js，颜色写进 style.color。
import { computed } from 'vue'
import { fileIconFor } from './fileIcons.js'

const props = defineProps({
  path: { type: String, default: '' },
})

const icon = computed(() => fileIconFor(props.path))
</script>

<template>
  <svg
    class="vsc-icon"
    width="16"
    height="16"
    viewBox="0 0 16 16"
    fill="none"
    stroke="currentColor"
    stroke-width="1"
    stroke-linecap="round"
    stroke-linejoin="round"
    :style="{ color: icon.color }"
    aria-hidden="true"
    focusable="false"
  >
    <path v-for="(d, index) in icon.shape" :key="index" :d="d" />
  </svg>
</template>
