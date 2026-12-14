<script setup>
// 内联 SVG 图标渲染器：16x16，stroke 用 currentColor，颜色跟随所在容器的文字颜色。
//
// 每个图标是 icons.js 里的一组 path d；这里只负责画出来，不做图标主题。
import { computed } from 'vue'
import { ICONS } from './icons.js'

const props = defineProps({
  name: { type: String, required: true },
  size: { type: Number, default: 16 },
})

const paths = computed(() => ICONS[props.name] || [])
</script>

<template>
  <svg
    class="vsc-icon"
    :width="size"
    :height="size"
    viewBox="0 0 16 16"
    fill="none"
    stroke="currentColor"
    stroke-width="1"
    stroke-linecap="round"
    stroke-linejoin="round"
    aria-hidden="true"
    focusable="false"
  >
    <path v-for="(d, index) in paths" :key="index" :d="d" />
  </svg>
</template>
