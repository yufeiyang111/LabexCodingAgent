<script setup>
// 文件树单行：twisty / 类型图标 / 名称 / 大小或加载指示器 / 焦点 / 多选 / 拖拽态。
//
// 行本身不加 tabindex：焦点模型是「容器 tabindex=0 + aria-activedescendant」。
import FileIcon from './icons/FileIcon.vue'
import FolderIcon from './icons/FolderIcon.vue'
import SpinnerIcon from './icons/SpinnerIcon.vue'
import { formatBytes } from '../composables/labels.js'

const props = defineProps({
  row: { type: Object, required: true },
  rowIndex: { type: Number, required: true },
  domId: { type: String, required: true },
  active: { type: Boolean, default: false },
  selected: { type: Boolean, default: false },
  focused: { type: Boolean, default: false },
  blurred: { type: Boolean, default: false },
  fresh: { type: Boolean, default: false },
  dragging: { type: Boolean, default: false },
  dropTarget: { type: Boolean, default: false },
  rowHeight: { type: Number, required: true },
  basePadding: { type: Number, required: true },
  indent: { type: Number, required: true },
})

const emit = defineEmits([
  'select',
  'contextmenu',
  'more',
  'dragstart',
  'dragover',
  'dragleave',
  'drop',
  'dragend',
])
</script>

<template>
  <!-- 「加载更多」行：整行按钮，点它等于对该目录续拉下一页。 -->
  <button
    v-if="props.row.kind === 'more'"
    :id="props.domId"
    type="button"
    class="wb-tree-row wb-tree-more"
    :class="{ 'is-focused': props.focused }"
    :data-row-index="props.rowIndex"
    :style="{
      height: `${props.rowHeight}px`,
      paddingLeft: `${props.basePadding + props.row.depth * props.indent}px`,
    }"
    :title="props.row.path"
    @click="emit('more', props.row.path)"
  >
    {{ props.row.name }}
  </button>
  <div
    v-else
    :id="props.domId"
    class="wb-tree-row"
    :class="{
      'is-active': props.active,
      'is-selected': props.selected,
      'is-focused': props.focused,
      'is-blurred': props.blurred,
      'is-expanded': props.row.isDir && props.row.expanded,
      'is-fresh': props.fresh,
      'is-dragging': props.dragging,
      'is-drop-target': props.dropTarget,
    }"
    draggable="true"
    role="treeitem"
    :aria-selected="props.focused ? 'true' : 'false'"
    :aria-expanded="props.row.isDir ? (props.row.expanded ? 'true' : 'false') : undefined"
    :data-row-index="props.rowIndex"
    :style="{
      height: `${props.rowHeight}px`,
      paddingLeft: `${props.basePadding + props.row.depth * props.indent}px`,
    }"
    :title="props.row.path"
    @click="emit('select', props.row, $event)"
    @contextmenu="emit('contextmenu', $event, props.row)"
    @dragstart="emit('dragstart', $event, props.row)"
    @dragover="emit('dragover', $event, props.row)"
    @dragleave="emit('dragleave', $event, props.row)"
    @drop="emit('drop', $event, props.row)"
    @dragend="emit('dragend', $event)"
  >
    <span class="wb-tree-twisty" aria-hidden="true">{{ props.row.isDir ? '▸' : '' }}</span>
    <FolderIcon v-if="props.row.isDir" :open="Boolean(props.row.expanded)" />
    <FileIcon v-else :path="props.row.path" />
    <span class="wb-tree-name">{{ props.row.name }}</span>
    <!-- 该目录的子项正在拉取：行右侧转圈，位置与大小列一致。 -->
    <SpinnerIcon v-if="props.row.loading" />
    <span v-else-if="!props.row.isDir" class="wb-tree-size mono">{{ formatBytes(props.row.size) }}</span>
  </div>
</template>
