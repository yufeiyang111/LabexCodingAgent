<script setup>
// 命令面板（Ctrl+Shift+P）：直接复用 QuickOpenPanel 的输入框、键盘与列表交互样式。
//
// 每一项显示所属菜单（group）、命令标签（label）与对应的快捷键（有才显示）。
import { onBeforeUnmount, onMounted } from 'vue'
import QuickOpenPanel from './QuickOpenPanel.vue'

const props = defineProps({
  palette: { type: Object, required: true },
})

const onDocMouseDown = (event) => {
  if (!props.palette.state.open) return
  const target = event.target
  if (target && typeof target.closest === 'function' && target.closest('.wb-quickopen-palette')) {
    return
  }
  props.palette.close()
}

onMounted(() => document.addEventListener('mousedown', onDocMouseDown))
onBeforeUnmount(() => document.removeEventListener('mousedown', onDocMouseDown))
</script>

<template>
  <QuickOpenPanel
    :open="props.palette.state.open"
    :query="props.palette.state.query"
    :results="props.palette.results.value"
    :index="props.palette.state.index"
    aria-label="命令面板"
    placeholder="输入命令名称或菜单名…"
    empty-text="没有匹配的命令"
    panel-class="wb-quickopen-palette"
    @input="props.palette.setQuery"
    @pick="props.palette.pick"
    @keydown="props.palette.onKeydown"
  >
    <template #item="{ row }">
      <span class="wb-quickopen-group">{{ row.group }}</span>
      <span class="wb-quickopen-label">{{ row.label }}</span>
      <span v-if="row.accelerator" class="wb-quickopen-kbd mono">{{ row.accelerator }}</span>
    </template>
  </QuickOpenPanel>
</template>
