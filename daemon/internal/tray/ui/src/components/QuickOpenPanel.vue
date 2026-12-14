<script setup>
// 快速打开浮层：输入框 + 结果列表。
//
// 只在已加载的树节点里做模糊匹配（见 useQuickOpen.js），不新增后端接口。
// 也作为命令面板（CommandPalette.vue）的公共基础浮层，通过 slot 与可选 props 复用交互和样式。
import { nextTick, ref, watch } from 'vue'
import FileIcon from './icons/FileIcon.vue'

const props = defineProps({
  open: { type: Boolean, default: false },
  query: { type: String, default: '' },
  results: { type: Array, default: () => [] },
  index: { type: Number, default: 0 },
  ariaLabel: { type: String, default: '快速打开' },
  placeholder: { type: String, default: '输入文件名的一部分' },
  emptyText: { type: String, default: '已加载的节点里没有匹配项；展开更多目录后再试。' },
  panelClass: { type: String, default: '' },
})

const emit = defineEmits(['input', 'pick', 'keydown'])

const inputEl = ref(null)
const listEl = ref(null)

watch(
  () => props.open,
  (open) => {
    if (!open) return
    nextTick(() => {
      if (inputEl.value) inputEl.value.focus()
    })
  },
)

watch(
  () => props.index,
  () => {
    if (!props.open) return
    nextTick(() => {
      const el = listEl.value && listEl.value.querySelector('.wb-quickopen-item.is-selected')
      if (el && el.scrollIntoView) el.scrollIntoView({ block: 'nearest' })
    })
  },
)

const baseName = (path) => String(path || '').split('/').pop() || path
const keyOf = (row, i) => (row && (row.id || row.path)) || i
</script>

<template>
  <div v-if="props.open" class="wb-quickopen" :class="props.panelClass" role="dialog" :aria-label="props.ariaLabel">
    <input
      ref="inputEl"
      class="wb-quickopen-input"
      type="text"
      :placeholder="props.placeholder"
      autocomplete="off"
      :value="props.query"
      @input="emit('input', $event.target.value)"
      @keydown="emit('keydown', $event)"
    />
    <div ref="listEl" class="wb-quickopen-list">
      <div
        v-for="(row, i) in props.results"
        :key="keyOf(row, i)"
        class="wb-quickopen-item"
        :class="{ 'is-selected': i === props.index }"
        @click="emit('pick', i)"
      >
        <slot name="item" :row="row" :index="i">
          <FileIcon :path="row.path" />
          <span>{{ baseName(row.path) }}</span>
          <span class="wb-quickopen-path">{{ row.path }}</span>
        </slot>
      </div>
      <div v-if="props.results.length === 0" class="wb-quickopen-empty">
        {{ props.emptyText }}
      </div>
    </div>
  </div>
</template>
