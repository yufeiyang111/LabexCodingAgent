<script setup>
// 文件资源管理器：懒加载 + 分页 + 虚拟滚动 + 键盘导航 + 多选 + 拖拽移动。
//
// 焦点模型保持「容器 tabindex=0 + aria-activedescendant」：行不加 tabindex。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import FileTreeRow from './FileTreeRow.vue'
import { loadMore, rootLoading, uiWorkspace, visibleRows } from '../composables/useWorkspace.js'
import { useTreeKeyboard } from '../composables/useTreeKeyboard.js'
import {
  isPathSelected,
  selectedPaths,
  selectRange,
  selectSingle,
  toggleSelect,
} from '../composables/useTreeSelection.js'
import { parentPathOf } from '../composables/workspacePaths.js'

const ROW_HEIGHT = 22
const OVERSCAN = 8
const BASE_PADDING = 8
const INDENT = 8
const FRESH_MS = 240
const TREE_DRAG_MIME = 'application/x-labex-tree-path'
const DROP_ROOT_TOKEN = '__root__'

const props = defineProps({
  activePath: { type: String, default: '' },
})

const emit = defineEmits(['select', 'contextmenu', 'move'])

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

const onScroll = (event) => {
  scrollTop.value = event.target.scrollTop
}

const activateRow = (row) => {
  if (row.kind === 'more') {
    loadMore(row.path)
    return
  }
  selectSingle(row.path)
  emit('select', row)
}

const { focusIndex, focusTo, onKeydown } = useTreeKeyboard({
  getRows: () => rows.value,
  rowHeight: ROW_HEIGHT,
  getViewportEl: () => viewport.value,
  onToggle: activateRow,
  onOpen: activateRow,
})

const onRowClick = (row, event) => {
  if (!row) return
  if (row.kind === 'more') {
    loadMore(row.path)
    return
  }
  focusTo(row.path)
  if (event && (event.ctrlKey || event.metaKey)) {
    toggleSelect(row.path)
    return
  }
  if (event && event.shiftKey) {
    selectRange(row.path, rows.value)
    return
  }
  selectSingle(row.path)
  emit('select', row)
}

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

// ===== 拖拽移动 =====
const draggingPath = ref('')
const dropTarget = ref('')

const isTreeDrag = (event) => {
  if (draggingPath.value !== '') return true
  const types = event && event.dataTransfer && event.dataTransfer.types
  return Boolean(types && typeof types.includes === 'function' && types.includes(TREE_DRAG_MIME))
}

const canMoveInto = (fromPath, toDirPath) => {
  if (!fromPath) return false
  if (parentPathOf(fromPath) === toDirPath) return false
  if (toDirPath === fromPath || toDirPath.startsWith(`${fromPath}/`)) return false
  return true
}

const clearDrag = () => {
  draggingPath.value = ''
  dropTarget.value = ''
}

const onRowDragStart = (event, row) => {
  if (!row || row.kind === 'more' || !row.path) return
  draggingPath.value = row.path
  dropTarget.value = ''
  if (event.dataTransfer) {
    event.dataTransfer.effectAllowed = 'move'
    event.dataTransfer.setData(TREE_DRAG_MIME, row.path)
  }
}

const onRowDragOver = (event, row) => {
  if (!isTreeDrag(event) || !row || !row.isDir) return
  const fromPath = draggingPath.value
  if (!canMoveInto(fromPath, row.path)) return
  event.preventDefault()
  event.stopPropagation()
  if (event.dataTransfer) event.dataTransfer.dropEffect = 'move'
  dropTarget.value = row.path
}

const onRowDragLeave = (event, row) => {
  if (!row || dropTarget.value !== row.path) return
  if (event.currentTarget && event.currentTarget.contains(event.relatedTarget)) return
  dropTarget.value = ''
}

const onRowDrop = (event, row) => {
  if (!isTreeDrag(event) || !row || !row.isDir) return
  event.preventDefault()
  event.stopPropagation()
  const from = draggingPath.value || (event.dataTransfer ? event.dataTransfer.getData(TREE_DRAG_MIME) : '')
  const to = row.path
  clearDrag()
  if (canMoveInto(from, to)) emit('move', { from, to })
}

const onViewportDragOver = (event) => {
  if (!isTreeDrag(event)) return
  if (!canMoveInto(draggingPath.value, '')) return
  event.preventDefault()
  if (event.dataTransfer) event.dataTransfer.dropEffect = 'move'
  dropTarget.value = DROP_ROOT_TOKEN
}

const onViewportDragLeave = (event) => {
  if (dropTarget.value !== DROP_ROOT_TOKEN) return
  if (viewport.value && viewport.value.contains(event.relatedTarget)) return
  dropTarget.value = ''
}

const onViewportDrop = (event) => {
  if (!isTreeDrag(event)) return
  event.preventDefault()
  const from = draggingPath.value || (event.dataTransfer ? event.dataTransfer.getData(TREE_DRAG_MIME) : '')
  clearDrag()
  if (canMoveInto(from, '')) emit('move', { from, to: '' })
}

const onRowContextMenu = (event, row) => {
  event.stopPropagation()
  focusTo(row.path)
  if (!isPathSelected(row.path)) selectSingle(row.path)
  emit('contextmenu', event, row)
}

const onViewportContextMenu = (event) => {
  emit('contextmenu', event, null)
}

const showEmptyHint = computed(() => {
  if (rootLoading.value) return false
  if (rows.value.length > 0) return false
  const root = uiWorkspace.nodes['']
  return !(root && root.notFound)
})

let observer = null

const readViewportHeight = () => {
  viewportHeight.value = viewport.value ? viewport.value.clientHeight : 0
}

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

const focusTree = () => {
  if (viewport.value) viewport.value.focus()
}

const revealPath = (path) => {
  focusTo(path)
}

const focusedRow = () => rows.value[focusIndex.value] || null
const getSelectedPaths = () => selectedPaths(rows.value)

defineExpose({ focusTree, revealPath, focusedRow, getSelectedPaths })
</script>

<template>
  <div class="wb-tree">
    <div
      ref="viewport"
      class="wb-tree-viewport"
      :class="{ 'is-drop-root': dropTarget === DROP_ROOT_TOKEN }"
      tabindex="0"
      role="tree"
      :aria-activedescendant="activeDescendant"
      @scroll="onScroll"
      @keydown="onKeydown"
      @contextmenu="onViewportContextMenu"
      @dragover="onViewportDragOver"
      @dragleave="onViewportDragLeave"
      @drop="onViewportDrop"
    >
      <div v-if="rootLoading" class="wb-tree-loading">正在读取…</div>
      <div v-else-if="showEmptyHint" class="wb-tree-empty">
        <span>此文件夹为空</span>
        <span class="wb-tree-empty-hint">右键新建文件或文件夹</span>
      </div>
      <div :style="{ height: `${totalHeight}px`, position: 'relative' }">
        <div :style="{ transform: `translateY(${offsetY}px)` }">
          <FileTreeRow
            v-for="(row, i) in windowRows"
            :key="row.path"
            :row="row"
            :row-index="startIndex + i"
            :dom-id="rowDomId(startIndex + i)"
            :active="row.path === props.activePath"
            :selected="isPathSelected(row.path)"
            :focused="startIndex + i === focusIndex"
            :blurred="!windowFocused"
            :fresh="isFresh(row)"
            :dragging="row.path === draggingPath"
            :drop-target="row.isDir && row.path === dropTarget"
            :row-height="ROW_HEIGHT"
            :base-padding="BASE_PADDING"
            :indent="INDENT"
            @select="onRowClick"
            @more="loadMore"
            @contextmenu="onRowContextMenu"
            @dragstart="onRowDragStart"
            @dragover="onRowDragOver"
            @dragleave="onRowDragLeave"
            @drop="onRowDrop"
            @dragend="clearDrag"
          />
        </div>
      </div>
    </div>
  </div>
</template>
