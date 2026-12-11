<script setup>
// 文件资源管理器：懒加载 + 分页 + 虚拟滚动 + 键盘导航。
//
// 虚拟滚动手写：固定行高 + 可视区行数 + overscan，不引入第三方虚拟列表——
// 桌面端行数就那么多，一个组件百来行足够。续拉按钮放在滚动区末尾，不参与虚拟化。
//
// 视口高度由 ResizeObserver 动态读取：布局铺满之后写死高度会直接错位。
//
// 焦点模型是「容器 tabindex=0 + aria-activedescendant」：行不加 tabindex，
// 虚拟滚动回收行的 DOM 时焦点留在容器上。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import FileTreeRow from './FileTreeRow.vue'
import { loadMore, rootLoading, uiWorkspace, visibleRows } from '../composables/useWorkspace.js'
import { useTreeKeyboard } from '../composables/useTreeKeyboard.js'

const ROW_HEIGHT = 22
const OVERSCAN = 8
const BASE_PADDING = 8
const INDENT = 8
// 刚展开的目录，它的子行做一次淡入；窗口过后摘掉 is-fresh，滚动时不会反复淡入。
const FRESH_MS = 240

const props = defineProps({
  // 当前打开的文件路径：树行用它标激活态。
  activePath: { type: String, default: '' },
})

const emit = defineEmits(['select', 'contextmenu'])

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

const { focusIndex, focusTo, onKeydown } = useTreeKeyboard({
  getRows: () => rows.value,
  rowHeight: ROW_HEIGHT,
  getViewportEl: () => viewport.value,
  onToggle: (row) => emit('select', row),
  onOpen: (row) => emit('select', row),
})

const rowDomId = (index) => `wb-tree-row-${index}`
const activeDescendant = computed(() =>
  rows.value.length > 0 ? rowDomId(focusIndex.value) : '',
)

const freshPrefix = ref('')
let freshTimer = null
let prevExpanded = new Set()

watch(
  () => uiWorkspace.expanded,
  (next) => {
    const keys = Object.keys(next || {})
    const added = keys.filter((key) => !prevExpanded.has(key))
    prevExpanded = new Set(keys)
    if (added.length === 0) return
    freshPrefix.value = added[added.length - 1]
    if (freshTimer) clearTimeout(freshTimer)
    freshTimer = setTimeout(() => {
      freshPrefix.value = ''
    }, FRESH_MS)
  },
)

const isFresh = (row) =>
  freshPrefix.value !== '' && String(row.path).startsWith(`${freshPrefix.value}/`)

const onRowContextMenu = (event, row) => emit('contextmenu', event, row)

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
  if (freshTimer) clearTimeout(freshTimer)
  freshTimer = null
  window.removeEventListener('blur', onWindowBlur)
  window.removeEventListener('focus', onWindowFocus)
})

// focusTree 给全局 Escape 与快捷键用；revealPath 给面包屑定位用。
const focusTree = () => {
  if (viewport.value) viewport.value.focus()
}

const revealPath = (path) => {
  focusTo(path)
}

defineExpose({ focusTree, revealPath })
</script>

<template>
  <div class="wb-tree">
    <div
      ref="viewport"
      class="wb-tree-viewport"
      tabindex="0"
      role="tree"
      :aria-activedescendant="activeDescendant"
      @scroll="onScroll"
      @keydown="onKeydown"
    >
      <div v-if="rootLoading" class="wb-tree-loading">正在读取…</div>
      <div :style="{ height: `${totalHeight}px`, position: 'relative' }">
        <div :style="{ transform: `translateY(${offsetY}px)` }">
          <FileTreeRow
            v-for="(row, i) in windowRows"
            :key="row.path"
            :row="row"
            :row-index="startIndex + i"
            :dom-id="rowDomId(startIndex + i)"
            :active="row.path === props.activePath"
            :focused="startIndex + i === focusIndex"
            :blurred="!windowFocused"
            :fresh="isFresh(row)"
            :row-height="ROW_HEIGHT"
            :base-padding="BASE_PADDING"
            :indent="INDENT"
            @select="emit('select', $event)"
            @contextmenu="onRowContextMenu"
          />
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
