<script setup>
// 管理对话框的单个工作区分区：标题 + 计数方框 + 右侧说明 + 行列表。
import WorkspaceListRow from './WorkspaceListRow.vue'
import { workspaceKey } from '../composables/useWorkspaceFilter.js'

const props = defineProps({
  title: { type: String, required: true },
  note: { type: String, default: '' },
  items: { type: Array, default: () => [] },
  kind: { type: String, required: true },
  currentKey: { type: String, default: '' },
  selectedKey: { type: String, default: '' },
})

const emit = defineEmits(['select', 'open', 'remove'])

const keyOf = (entry) => workspaceKey(entry, props.kind)
</script>

<template>
  <section class="vsc-dlg-sec">
    <div class="vsc-dlg-sec-head">
      <span class="vsc-dlg-sec-title">{{ title }}</span>
      <span class="vsc-dlg-count">{{ items.length }}</span>
      <span v-if="note" class="vsc-dlg-sec-note">{{ note }}</span>
    </div>
    <div class="vsc-dlg-list">
      <WorkspaceListRow
        v-for="entry in items"
        :key="keyOf(entry)"
        :entry="entry"
        :kind="kind"
        :is-current="keyOf(entry) === currentKey"
        :is-selected="keyOf(entry) === selectedKey"
        @select="emit('select', keyOf(entry))"
        @open="emit('open', entry)"
        @remove="emit('remove', entry.id)"
      />
    </div>
  </section>
</template>
