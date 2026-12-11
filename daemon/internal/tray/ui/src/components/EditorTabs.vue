<script setup>
// 多标签条：未保存显示圆点，hover 时圆点变成 ×；保存失败显示红点；中键点击关闭标签。
const props = defineProps({
  tabs: { type: Array, default: () => [] },
  activeId: { type: String, default: '' },
})

const emit = defineEmits(['activate', 'close'])

const baseName = (path) => String(path || '').split('/').pop() || path

// 中键点击关闭该标签；左键交给 click 切换，不在这里拦。
const onTabMouseDown = (event, id) => {
  if (event.button !== 1) return
  event.preventDefault()
  emit('close', id)
}
</script>

<template>
  <div class="wb-tabs">
    <div
      v-for="tab in props.tabs"
      :key="tab.id"
      class="wb-tab"
      :class="{
        'is-active': tab.id === props.activeId,
        'is-dirty': tab.dirty,
        'is-error': tab.saveError,
      }"
      :title="tab.path"
      @click="emit('activate', tab.id)"
      @mousedown="onTabMouseDown($event, tab.id)"
    >
      <span class="wb-tab-name">{{ baseName(tab.path) }}</span>
      <button
        type="button"
        class="wb-tab-close"
        aria-label="关闭标签"
        @click.stop="emit('close', tab.id)"
      >
        <span class="wb-tab-dot" aria-hidden="true">●</span>
        <span class="wb-tab-x" aria-hidden="true">×</span>
      </button>
    </div>
  </div>
</template>
