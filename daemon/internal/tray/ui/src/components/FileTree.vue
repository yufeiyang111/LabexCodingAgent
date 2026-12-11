<script setup>
// 文件资源管理器：懒加载 + 分页 + 虚拟滚动。
//
// 虚拟滚动手写：固定行高 + 可视区行数 + overscan，不引入第三方虚拟列表——
// 桌面端行数就那么多，一个组件百来行足够。续拉按钮放在滚动区末尾，不参与虚拟化。
import { computed, ref } from 'vue'
import { formatBytes } from '../composables/labels.js'
import { loadMore, uiWorkspace, visibleRows } from '../composables/useWorkspace.js'

const ROW_HEIGHT = 24
const OVERSCAN = 8
const VIEWPORT_HEIGHT = 480

const emit = defineEmits(['select'])

const scrollTop = ref(0)
const rows = computed(() => visibleRows.value)

const totalHeight = computed(() => rows.value.length * ROW_HEIGHT)
const startIndex = computed(() =>
  Math.max(0, Math.floor(scrollTop.value / ROW_HEIGHT) - OVERSCAN),
)
const endIndex = computed(() =>
  Math.min(rows.value.length, Math.ceil((scrollTop.value + VIEWPORT_HEIGHT) / ROW_HEIGHT) + OVERSCAN),
)
const windowRows = computed(() => rows.value.slice(startIndex.value, endIndex.value))
const offsetY = computed(() => startIndex.value * ROW_HEIGHT)

const parentPathOf = (path) => {
  const cut = String(path || '').lastIndexOf('/')
  return cut < 0 ? '' : path.slice(0, cut)
}

// 末行的父目录还有下一页时，在滚动区末尾渲染「加载更多」。
const morePath = computed(() => {
  const list = rows.value
  if (list.length === 0) return ''
  const parent = parentPathOf(list[list.length - 1].path)
  const node = uiWorkspace.nodes[parent]
  return node && node.hasMore ? parent : ''
})

const onScroll = (event) => {
  scrollTop.value = event.target.scrollTop
}
</script>

<template>
  <div class="wb-tree">
    <div class="wb-tree-viewport" :style="{ height: `${VIEWPORT_HEIGHT}px` }" @scroll="onScroll">
      <div :style="{ height: `${totalHeight}px`, position: 'relative' }">
        <div :style="{ transform: `translateY(${offsetY}px)` }">
          <div
            v-for="row in windowRows"
            :key="row.path"
            class="wb-tree-row"
            :style="{ height: `${ROW_HEIGHT}px`, paddingLeft: `${8 + row.depth * 14}px` }"
            @click="emit('select', row)"
          >
            <span class="wb-tree-twisty" aria-hidden="true">
              {{ row.isDir ? (row.expanded ? '▾' : '▸') : '' }}
            </span>
            <span class="wb-tree-name" :class="{ 'is-dir': row.isDir }">{{ row.name }}</span>
            <span v-if="!row.isDir" class="wb-tree-size mono">{{ formatBytes(row.size) }}</span>
          </div>
        </div>
      </div>
      <button v-if="morePath" type="button" class="btn is-ghost wb-tree-more" @click="loadMore(morePath)">
        加载更多
      </button>
    </div>
  </div>
</template>
