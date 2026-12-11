<script setup>
// 文件类型图标：Seti 字体字形 + 主题色（与 VS Code 默认图标主题一致）。
//
// 字形来自 assets/seti/seti.woff 的私有区码点；颜色取 setiGlyphs.js 里的深色 / 浅色
// 两套值，由 useIconTheme 决定用哪一套。字形本身不带颜色，颜色走 style.color。
import { computed } from 'vue'
import { setiIconFor } from './setiIcon.js'
import { useIconTheme } from '../../composables/useIconTheme.js'

const props = defineProps({
  path: { type: String, default: '' },
})

const isDark = useIconTheme()
const icon = computed(() => setiIconFor(props.path, isDark.value))
</script>

<template>
  <span class="seti-glyph" :style="{ color: icon.color }" aria-hidden="true">{{ icon.glyph }}</span>
</template>
