<script setup>
// 管理对话框的单行（54px）：图标、名称、完整路径、状态徽章与本地移除动作。
import { computed } from 'vue'
import WorkspaceKindIcon from './icons/WorkspaceKindIcon.vue'
import { formatRelativeTime, workspaceLabel } from '../composables/labels.js'

const props = defineProps({
  entry: { type: Object, required: true },
  kind: { type: String, required: true },
  isCurrent: { type: Boolean, default: false },
  isSelected: { type: Boolean, default: false },
})

const emit = defineEmits(['select', 'open', 'remove'])

const label = computed(() => workspaceLabel({ ...props.entry, kind: props.kind }))
const relTime = computed(() =>
  props.kind === 'local' && props.entry.exists
    ? formatRelativeTime(props.entry.lastOpenedAt)
    : '',
)
</script>

<template>
  <div
    class="vsc-dlg-row"
    :class="{
      'is-current': isCurrent,
      'is-selected': isSelected,
      'is-disabled': !entry.exists,
    }"
  >
    <button
      type="button"
      class="vsc-dlg-row-btn"
      :disabled="!entry.exists"
      @click="emit('select')"
      @dblclick="emit('open')"
    >
      <span class="vsc-dlg-row-icon" :class="`is-${kind}`">
        <WorkspaceKindIcon :kind="kind" :size="20" />
      </span>
      <span class="vsc-dlg-row-main">
        <span class="vsc-dlg-row-name">{{ label }}</span>
        <span class="vsc-dlg-row-path mono" :title="entry.path">{{ entry.path }}</span>
      </span>
    </button>

    <div class="vsc-dlg-row-meta">
      <span v-if="kind === 'cloud'" class="vsc-badge">项目 {{ entry.projectId }}</span>
      <span v-if="isCurrent" class="vsc-badge vsc-badge-ok">当前</span>
      <span v-if="!entry.exists" class="vsc-badge vsc-badge-warn">⚠ 目录不存在</span>
      <span v-if="kind === 'local'" class="vsc-dlg-row-trailing">
        <span v-if="relTime" class="vsc-dlg-row-time">{{ relTime }}</span>
        <button
          type="button"
          class="vsc-dlg-btn vsc-dlg-btn-ghost vsc-dlg-remove"
          title="从列表移除（不删磁盘内容）"
          @click.stop="emit('remove')"
        >
          移除
        </button>
      </span>
    </div>
  </div>
</template>
