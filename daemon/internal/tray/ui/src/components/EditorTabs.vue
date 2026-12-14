<script setup>
// 多标签条：未保存圆点 / 失败红点 / 中键关闭 / 保存旋转 / 右键菜单 / 原生 HTML5 拖拽排序。
//
// 打开动画只在「标签数量增加」时给新增标签加 is-opening：拖拽重排与切换不触发。
import { nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import FileIcon from './icons/FileIcon.vue'
import SpinnerIcon from './icons/SpinnerIcon.vue'

const props = defineProps({
  tabs: { type: Array, default: () => [] },
  activeId: { type: String, default: '' },
})

const emit = defineEmits(['activate', 'close', 'contextmenu', 'reorder'])

const SCROLL_STEP = 160
const TAB_DRAG_MIME = 'application/x-labex-tab'

const strip = ref(null)
const overflowing = ref(false)
const atStart = ref(true)
const atEnd = ref(true)

const draggingId = ref('')
const dropHint = ref({ id: '', side: '' })

const baseName = (path) => String(path || '').split('/').pop() || path

const onTabMouseDown = (event, id) => {
  if (event.button !== 1) return
  event.preventDefault()
  emit('close', id)
}

const onTabContextMenu = (event, tab) => emit('contextmenu', event, tab)

const isTabDrag = (event) => {
  if (draggingId.value !== '') return true
  const types = event.dataTransfer && event.dataTransfer.types
  return Boolean(types && typeof types.includes === 'function' && types.includes(TAB_DRAG_MIME))
}

const onDragStart = (event, tab) => {
  draggingId.value = tab.id
  dropHint.value = { id: '', side: '' }
  if (event.dataTransfer) {
    event.dataTransfer.effectAllowed = 'move'
    event.dataTransfer.setData(TAB_DRAG_MIME, tab.id)
  }
}

const onDragOver = (event, tab) => {
  if (!isTabDrag(event)) return
  event.preventDefault()
  if (event.dataTransfer) event.dataTransfer.dropEffect = 'move'
  if (tab.id === draggingId.value) {
    dropHint.value = { id: '', side: '' }
    return
  }
  const rect = event.currentTarget.getBoundingClientRect()
  const side = event.clientX - rect.left < rect.width / 2 ? 'before' : 'after'
  dropHint.value = { id: tab.id, side }
}

const onDragLeave = (event, tab) => {
  if (dropHint.value.id !== tab.id) return
  if (event.currentTarget.contains(event.relatedTarget)) return
  dropHint.value = { id: '', side: '' }
}

const onDrop = (event, tab, index) => {
  if (!isTabDrag(event)) return
  event.preventDefault()
  const fromId =
    draggingId.value || (event.dataTransfer ? event.dataTransfer.getData(TAB_DRAG_MIME) : '')
  const side = dropHint.value.id === tab.id ? dropHint.value.side : 'before'
  draggingId.value = ''
  dropHint.value = { id: '', side: '' }
  if (!fromId || fromId === tab.id) return
  const fromIndex = props.tabs.findIndex((item) => item.id === fromId)
  if (fromIndex < 0) return
  const rawIndex = side === 'after' ? index + 1 : index
  const toIndex = fromIndex < rawIndex ? rawIndex - 1 : rawIndex
  if (toIndex !== fromIndex) emit('reorder', fromId, toIndex)
}

const onDragEnd = () => {
  draggingId.value = ''
  dropHint.value = { id: '', side: '' }
}

const openingId = ref('')
let openTimer = null
let prevCount = props.tabs.length

watch(
  () => props.tabs.length,
  (count) => {
    const added = count - prevCount
    prevCount = count
    nextTick(measure)
    if (added <= 0) return
    const last = props.tabs[props.tabs.length - 1]
    if (!last) return
    openingId.value = last.id
    if (openTimer) clearTimeout(openTimer)
    openTimer = setTimeout(() => {
      openingId.value = ''
    }, 160)
  },
)

const measure = () => {
  const el = strip.value
  if (!el) return
  overflowing.value = el.scrollWidth > el.clientWidth + 1
  atStart.value = el.scrollLeft <= 0
  atEnd.value = el.scrollLeft + el.clientWidth >= el.scrollWidth - 1
}

const scrollBy = (delta) => {
  const el = strip.value
  if (!el) return
  el.scrollLeft += delta
  measure()
}

const revealActive = () => {
  const el = strip.value
  if (!el) return
  const index = props.tabs.findIndex((tab) => tab.id === props.activeId)
  if (index < 0) return
  const tabEl = el.children[index]
  if (!tabEl) return
  const left = tabEl.offsetLeft
  const right = left + tabEl.offsetWidth
  if (left < el.scrollLeft) {
    el.scrollLeft = left
  } else if (right > el.scrollLeft + el.clientWidth) {
    el.scrollLeft = right - el.clientWidth
  }
  measure()
}

watch(
  () => props.activeId,
  () => {
    nextTick(revealActive)
  },
)

let observer = null

onMounted(() => {
  measure()
  if (typeof ResizeObserver !== 'undefined' && strip.value) {
    observer = new ResizeObserver(measure)
    observer.observe(strip.value)
  }
})

onBeforeUnmount(() => {
  if (observer) observer.disconnect()
  observer = null
  if (openTimer) clearTimeout(openTimer)
  openTimer = null
})
</script>

<template>
  <div class="wb-tabs-bar">
    <button
      v-if="overflowing"
      type="button"
      class="wb-tabs-scroll"
      aria-label="向左滚动标签"
      :disabled="atStart"
      @click="scrollBy(-SCROLL_STEP)"
    >
      ‹
    </button>
    <div ref="strip" class="wb-tabs" @scroll="measure">
      <div
        v-for="(tab, index) in props.tabs"
        :key="tab.id"
        class="wb-tab"
        :class="{
          'is-active': tab.id === props.activeId,
          'is-dirty': tab.dirty,
          'is-error': tab.saveError,
          'is-opening': tab.id === openingId,
          'is-dragging': tab.id === draggingId,
          'is-drop-before': dropHint.id === tab.id && dropHint.side === 'before',
          'is-drop-after': dropHint.id === tab.id && dropHint.side === 'after',
        }"
        draggable="true"
        :title="tab.path"
        @click="emit('activate', tab.id)"
        @mousedown="onTabMouseDown($event, tab.id)"
        @contextmenu="onTabContextMenu($event, tab)"
        @dragstart="onDragStart($event, tab)"
        @dragover="onDragOver($event, tab)"
        @dragleave="onDragLeave($event, tab)"
        @drop="onDrop($event, tab, index)"
        @dragend="onDragEnd"
      >
        <FileIcon :path="tab.path" />
        <span class="wb-tab-name">{{ baseName(tab.path) }}</span>
        <button
          type="button"
          class="wb-tab-close"
          aria-label="关闭标签"
          @click.stop="emit('close', tab.id)"
        >
          <SpinnerIcon v-if="tab.saving" />
          <template v-else>
            <span class="wb-tab-dot" aria-hidden="true">●</span>
            <span class="wb-tab-x" aria-hidden="true">×</span>
          </template>
        </button>
      </div>
    </div>
    <button
      v-if="overflowing"
      type="button"
      class="wb-tabs-scroll"
      aria-label="向右滚动标签"
      :disabled="atEnd"
      @click="scrollBy(SCROLL_STEP)"
    >
      ›
    </button>
  </div>
</template>
