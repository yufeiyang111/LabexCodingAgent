<script setup>
// 文件夹图标：VS Code 自带的 folder / folder-open 图形，按主题选深 / 浅两套。
//
// Seti 的图标主题里没有 folder 定义（folder / folderNames 等键都不存在），
// VS Code 在这种情况下用 theme-defaults 自带的文件夹图形，所以这里也是它。
import { computed } from 'vue'
import folderDark from '../../assets/seti/folder-dark.svg'
import folderLight from '../../assets/seti/folder-light.svg'
import folderOpenDark from '../../assets/seti/folder-open-dark.svg'
import folderOpenLight from '../../assets/seti/folder-open-light.svg'
import { useIconTheme } from '../../composables/useIconTheme.js'

const props = defineProps({
  open: { type: Boolean, default: false },
})

const isDark = useIconTheme()
const src = computed(() => {
  if (props.open) return isDark.value ? folderOpenDark : folderOpenLight
  return isDark.value ? folderDark : folderLight
})
</script>

<template>
  <img class="vsc-folder-icon" :src="src" width="16" height="16" alt="" aria-hidden="true" />
</template>
