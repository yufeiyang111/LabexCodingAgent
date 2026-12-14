<script setup>
// 编辑器区：标签条 + 面包屑 + Monaco + 快速打开 + 空态。
//
// 从 WorkbenchView 拆出来：本轮要加工具栏与标签菜单，主视图会顶到 400 行门禁。
// 拆的边界是「渲染」——所有状态仍来自 useEditor / useWorkspace 单例与 props，
// 这里不新建任何状态，也不发请求。
import { nextTick, ref } from 'vue'
import EditorTabs from './EditorTabs.vue'
import MonacoHost from './MonacoHost.vue'
import QuickOpenPanel from './QuickOpenPanel.vue'
import WorkbenchEmpty from './WorkbenchEmpty.vue'
import WorkspaceBreadcrumbs from './WorkspaceBreadcrumbs.vue'
import {
  activateTab,
  activeTab,
  closeTab,
  cycleIndent,
  INDENT_MODES,
  moveTab,
  saveActive,
  setCursor,
  setScrollTop,
  uiEditor,
  updateContent,
} from '../composables/useEditor.js'

const props = defineProps({
  projectId: { type: Number, default: null },
  emptyState: { type: Object, default: null },
  // useQuickOpen 的返回对象：状态留在 WorkbenchView（全局快捷键与菜单要它），
  // 只把渲染交给这里。
  quickOpen: { type: Object, required: true },
})

const emit = defineEmits(['reveal', 'tab-contextmenu', 'open-folder', 'cursor', 'scroll'])

const monacoRef = ref(null)

const openTabUids = () => uiEditor.tabs.map((tab) => tab.uid)

const indentLabel = () => {
  const tab = activeTab.value
  if (!tab) return ''
  const mode = INDENT_MODES.find(
    (item) => item.tabSize === tab.tabSize && item.insertSpaces === tab.insertSpaces,
  )
  return mode ? mode.label : ''
}

const onInput = (value) => {
  const tab = activeTab.value
  if (tab) updateContent(tab.id, value)
}

const onCursor = (line, column) => {
  setCursor(line, column)
  emit('cursor')
}

const onScroll = (scrollTop) => {
  setScrollTop(scrollTop)
  emit('scroll')
}

const onCycleIndent = () => {
  if (activeTab.value) cycleIndent(activeTab.value.id)
}

const revealLine = (line) => {
  if (monacoRef.value) monacoRef.value.revealLine(line)
}

// focusEditor 给「新建文件」用：建完下一步就是打字，别让用户再点一次编辑区。
//
// 要等 MonacoHost 真的挂上：新建文件会让 activeTab 从空变成有值，
// 那一帧里 MonacoHost 还在 v-if 的另一侧。
const focusEditor = async () => {
  await nextTick()
  await nextTick()
  if (monacoRef.value) monacoRef.value.focusEditor()
}

const onTabContextMenu = (event, tab) => emit('tab-contextmenu', event, tab)

// 状态栏要的派生值从同一个单例算，不重复持有状态。
defineExpose({ revealLine, indentLabel, focusEditor })
</script>

<template>
  <section class="wb-main">
    <EditorTabs
      :tabs="uiEditor.tabs"
      :active-id="uiEditor.activeId"
      @activate="activateTab"
      @close="closeTab"
      @reorder="moveTab"
      @contextmenu="onTabContextMenu"
    />
    <WorkspaceBreadcrumbs
      v-if="activeTab"
      :path="activeTab.path"
      @reveal="(path, isLast) => emit('reveal', path, isLast)"
    />
    <div v-if="uiEditor.error" class="wb-alert">{{ uiEditor.error }}</div>
    <div class="wb-editor-area">
      <MonacoHost
        v-if="activeTab"
        ref="monacoRef"
        :tab-id="activeTab.uid"
        :model-value="activeTab.content"
        :language="activeTab.language"
        :open-tab-ids="openTabUids()"
        :tab-size="activeTab.tabSize"
        :insert-spaces="activeTab.insertSpaces"
        :reveal-seq="activeTab.revealSeq || 0"
        @update:model-value="onInput"
        @cursor="onCursor"
        @scroll="onScroll"
        @save="saveActive"
        @blur="saveActive"
      />
      <WorkbenchEmpty v-else :state="props.emptyState" @action="emit('open-folder')" />
      <div v-if="uiEditor.loading" class="wb-editor-loading">正在打开文件…</div>
      <QuickOpenPanel
        :open="props.quickOpen.state.open"
        :query="props.quickOpen.state.query"
        :results="props.quickOpen.results.value"
        :index="props.quickOpen.state.index"
        @input="props.quickOpen.setQuery"
        @pick="props.quickOpen.pick"
        @keydown="props.quickOpen.onKeydown"
      />
    </div>
  </section>
</template>
