<script setup>
// 多标签条：未保存显示 ●，保存失败显示红点。
const props = defineProps({
  tabs: { type: Array, default: () => [] },
  activeId: { type: String, default: '' },
})

const emit = defineEmits(['activate', 'close'])

const baseName = (path) => String(path || '').split('/').pop() || path
</script>

<template>
  <div class="wb-tabs">
    <div
      v-for="tab in props.tabs"
      :key="tab.id"
      class="wb-tab"
      :class="{ 'is-active': tab.id === props.activeId }"
      :title="tab.path"
      @click="emit('activate', tab.id)"
    >
      <span class="wb-tab-dot" :class="{ 'is-dirty': tab.dirty, 'is-error': tab.saveError }" aria-hidden="true">
        {{ tab.saveError ? '●' : tab.dirty ? '●' : '' }}
      </span>
      <span class="wb-tab-name">{{ baseName(tab.path) }}</span>
      <button
        type="button"
        class="wb-tab-close"
        aria-label="关闭标签"
        @click.stop="emit('close', tab.id)"
      >
        ×
      </button>
    </div>
  </div>
</template>
