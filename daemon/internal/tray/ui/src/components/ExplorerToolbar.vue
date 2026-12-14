<script setup>
// 资源管理器工具栏：新建文件 / 新建文件夹 / 折叠全部 / 刷新。
//
// 四个都是 20x20 图标按钮，hover 走 --vsc-list-hover，title 写中文全称。
// 新建走右键菜单的内联输入行（useExplorerActions.startNewFile），不另开对话框。
import AppIcon from './icons/AppIcon.vue'

const emit = defineEmits(['new-file', 'new-folder', 'collapse-all', 'refresh'])
</script>

<template>
  <div class="wb-explorer-toolbar" role="toolbar" aria-label="资源管理器操作">
    <button type="button" class="wb-tool-btn" title="新建文件" aria-label="新建文件" @click="emit('new-file')">
      <AppIcon name="newFile" :size="14" />
    </button>
    <button type="button" class="wb-tool-btn" title="新建文件夹" aria-label="新建文件夹" @click="emit('new-folder')">
      <AppIcon name="newFolder" :size="14" />
    </button>
    <span class="wb-tool-spacer"></span>
    <button type="button" class="wb-tool-btn" title="折叠全部" aria-label="折叠全部" @click="emit('collapse-all')">
      <AppIcon name="collapseAll" :size="14" />
    </button>
    <button type="button" class="wb-tool-btn" title="刷新" aria-label="刷新" @click="emit('refresh')">
      <AppIcon name="refresh" :size="14" />
    </button>
  </div>
</template>
