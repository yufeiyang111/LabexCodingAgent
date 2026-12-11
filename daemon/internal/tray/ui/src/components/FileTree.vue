<script setup>
// 文件资源管理器：懒加载 + 分页 + 虚拟滚动。
//
// 虚拟滚动手写：固定行高 + 可视区行数 + overscan，不引入第三方虚拟列表——
// 桌面端行数就那么多，一个组件百来行足够。续拉按钮放在滚动区末尾，不参与虚拟化。
//
// 视口高度由 ResizeObserver 动态读取：布局铺满之后写死高度会直接错位。
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import AppIcon from './icons/AppIcon.vue'
import { formatBytes } from '../composables/labels.js'
import { loadMore, uiWorkspace, visibleRows } from '../composables/useWorkspace.js'

const ROW_HEIGHT = 22
const OVERSCAN = 8
const BASE_PADDING = 8
const INDENT = 8

const props = defineProps({
  // 当前打开的文件路径：树行用它标激活态。
  activePath: { type: String, default: '' },
})

const emit = defineEmits(['select'])

const viewport = ref(null)
const scrollTop = ref(0)
const viewportHeight = ref(0)
const windowFocused = ref(true)
const rows = computed(() => visibleRows.value)

const totalHeight = computed(() => rows.value.length * ROW_HEIGHT)
const startIndex = computed(() =>
  Math.max(0, Math.floor(scrollTop.value / ROW_HEIGHT) - OVERSCAN),
)
const endIndex = computed(() =>
  Math.min(
    rows.value.length,
    Math.ceil((scrollTop.value + viewportHeight.value) / ROW_HEIGHT) + OVERSCAN,
  ),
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

let observer = null

const readViewportHeight = () => {
  viewportHeight.value = viewport.value ? viewport.value.clientHeight : 0
}

// 窗口失焦时当前文件换成失焦选中色（VS Code 的行为）。
const onWindowBlur = () => {
  windowFocused.value = false
}

const onWindowFocus = () => {
  windowFocused.value = true
}

onMounted(() => {
  readViewportHeight()
  if (typeof ResizeObserver !== 'undefined' && viewport.value) {
    observer = new ResizeObserver(readViewportHeight)
    observer.observe(viewport.value)
  }
  window.addEventListener('blur', onWindowBlur)
  window.addEventListener('focus', onWindowFocus)
})

onBeforeUnmount(() => {
  if (observer) observer.disconnect()
  observer = null
  window.removeEventListener('blur', onWindowBlur)
  window.removeEventListener('focus', onWindowFocus)
})
</script>

<template>
  <div class="wb-tree">
    <div ref="viewport" class="wb-tree-viewport" @scroll="onScroll">
      <div :style="{ height: `${totalHeight}px`, position: 'relative' }">
        <div :style="{ transform: `translateY(${offsetY}px)` }">
          <div
            v-for="row in windowRows"
            :key="row.path"
            class="wb-tree-row"
            :class="{
              'is-active': row.path === props.activePath,
              'is-blurred': !windowFocused,
            }"
            :style="{
              height: `${ROW_HEIGHT}px`,
              paddingLeft: `${BASE_PADDING + row.depth * INDENT}px`,
            }"
            :title="row.path"
            @click="emit('select', row)"
          >
            <span class="wb-tree-twisty" aria-hidden="true">
              {{ row.isDir ? (row.expanded ? '▾' : '▸') : '' }}
            </span>
            <AppIcon :name="row.isDir ? (row.expanded ? 'folderOpen' : 'folder') : 'file'" />
            <span class="wb-tree-name">{{ row.name }}</span>
            <span v-if="!row.isDir" class="wb-tree-size mono">{{ formatBytes(row.size) }}</span>
          </div>
        </div>
      </div>
      <button
        v-if="morePath"
        type="button"
        class="wb-tree-more"
        @click="loadMore(morePath)"
      >
        加载更多
      </button>
    </div>
  </div>
</template>
