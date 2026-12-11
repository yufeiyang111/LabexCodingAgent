<script setup>
// 多标签条：未保存显示圆点，hover 时圆点变成 ×；保存失败显示红点；中键点击关闭标签；
// 保存进行中显示旋转指示器。
//
// 标签超出容器宽度时左右各出一个滚动按钮，滚到端头时置灰；激活标签始终滚到可见。
import { nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import FileIcon from './icons/FileIcon.vue'
import SpinnerIcon from './icons/SpinnerIcon.vue'

const props = defineProps({
  tabs: { type: Array, default: () => [] },
  activeId: { type: String, default: '' },
})

const emit = defineEmits(['activate', 'close'])

const SCROLL_STEP = 160

const strip = ref(null)
const overflowing = ref(false)
const atStart = ref(true)
const atEnd = ref(true)

const baseName = (path) => String(path || '').split('/').pop() || path

// 中键点击关闭该标签；左键交给 click 切换，不在这里拦。
const onTabMouseDown = (event, id) => {
  if (event.button !== 1) return
  event.preventDefault()
  emit('close', id)
}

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

// 激活标签必须始终可见：按下标取 DOM 节点，不拼选择器（tabId 里带 ':' 与 '/'）。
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

watch(
  () => props.tabs.length,
  () => {
    nextTick(measure)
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
