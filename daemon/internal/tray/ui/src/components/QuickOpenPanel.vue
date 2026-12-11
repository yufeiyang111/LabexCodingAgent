<script setup>
// 快速打开浮层：输入框 + 结果列表。
//
// 只在已加载的树节点里做模糊匹配（见 useQuickOpen.js），不新增后端接口。
// 浮在编辑器区顶部居中，Escape 关闭，Enter 打开选中项，↑↓ 选择。
import { nextTick, ref, watch } from 'vue'
import FileIcon from './icons/FileIcon.vue'

const props = defineProps({
  open: { type: Boolean, default: false },
  query: { type: String, default: '' },
  results: { type: Array, default: () => [] },
  index: { type: Number, default: 0 },
})

const emit = defineEmits(['input', 'pick', 'keydown'])

const inputEl = ref(null)

watch(
  () => props.open,
  (open) => {
    if (!open) return
    nextTick(() => {
      if (inputEl.value) inputEl.value.focus()
    })
  },
)

const baseName = (path) => String(path || '').split('/').pop() || path
</script>

<template>
  <div v-if="props.open" class="wb-quickopen" role="dialog" aria-label="快速打开">
    <input
      ref="inputEl"
      class="wb-quickopen-input"
      type="text"
      placeholder="输入文件名的一部分"
      autocomplete="off"
      :value="props.query"
      @input="emit('input', $event.target.value)"
      @keydown="emit('keydown', $event)"
    />
    <div class="wb-quickopen-list">
      <div
        v-for="(row, i) in props.results"
        :key="row.path"
        class="wb-quickopen-item"
        :class="{ 'is-selected': i === props.index }"
        @click="emit('pick', i)"
      >
        <FileIcon :path="row.path" />
        <span>{{ baseName(row.path) }}</span>
        <span class="wb-quickopen-path">{{ row.path }}</span>
      </div>
      <div v-if="props.results.length === 0" class="wb-quickopen-empty">
        已加载的节点里没有匹配项；展开更多目录后再试。
      </div>
    </div>
  </div>
</template>
