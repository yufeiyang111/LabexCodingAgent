<script setup>
// Side Bar 顶部视图切换条：资源管理器 / 搜索（无圆角、1px 底线高亮）。
import AppIcon from './icons/AppIcon.vue'
import { PANEL_EXPLORER, PANEL_SEARCH } from '../composables/useSidebarPanel.js'

const props = defineProps({
  panel: { type: String, default: PANEL_EXPLORER },
})

const emit = defineEmits(['change'])
</script>

<template>
  <div class="wb-side-tabs" role="tablist" aria-label="侧栏视图切换">
    <button
      type="button"
      class="wb-side-tab"
      :class="{ 'is-active': props.panel === PANEL_EXPLORER }"
      role="tab"
      :aria-selected="props.panel === PANEL_EXPLORER ? 'true' : 'false'"
      @click="emit('change', PANEL_EXPLORER)"
    >
      <AppIcon name="folder" :size="13" />
      <span>资源管理器</span>
    </button>
    <button
      type="button"
      class="wb-side-tab"
      :class="{ 'is-active': props.panel === PANEL_SEARCH }"
      role="tab"
      :aria-selected="props.panel === PANEL_SEARCH ? 'true' : 'false'"
      title="在工作区中搜索 (Ctrl+Shift+F)"
      @click="emit('change', PANEL_SEARCH)"
    >
      <AppIcon name="search" :size="13" />
      <span>搜索</span>
    </button>
  </div>
</template>
