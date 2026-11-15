<template>
  <div class="ws-sidebar-panel cp-panel">
    <div class="cp-header">
      <span class="cp-header-title">会话</span>
      <button class="cp-icon-btn" type="button" title="新建会话" aria-label="新建会话" @click="$emit('create')">
        <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" aria-hidden="true"><circle cx="12" cy="12" r="9"/><line x1="12" y1="8" x2="12" y2="16"/><line x1="8" y1="12" x2="16" y2="12"/></svg>
      </button>
    </div>

    <div class="cp-list" role="list" @scroll="closeMenu">
      <div
        v-for="conversation in visibleConversations"
        :key="conversation.conversationId"
        class="cp-item"
        role="listitem"
        :class="{ active: currentConversationId === conversation.conversationId, 'menu-open': menuOpenId === conversation.conversationId }"
        :title="conversation.title || '新对话'"
        @click="$emit('select', conversation)"
      >
        <span class="cp-item-lead" aria-hidden="true">
          <span v-if="runningConversationId === conversation.conversationId" class="cp-spinner"></span>
        </span>
        <span class="cp-item-title">{{ conversation.title || '新对话' }}</span>
        <span class="cp-item-time" :title="formatFullTime(conversationActivityTime(conversation))">
          {{ formatRelativeTime(conversationActivityTime(conversation), now) }}
        </span>
        <button
          class="cp-more-btn"
          type="button"
          title="更多操作"
          aria-label="更多操作"
          aria-haspopup="menu"
          :aria-expanded="menuOpenId === conversation.conversationId"
          @click.stop="toggleMenu(conversation, $event)"
        >
          <svg width="14" height="14" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><circle cx="5" cy="12" r="1.6"/><circle cx="12" cy="12" r="1.6"/><circle cx="19" cy="12" r="1.6"/></svg>
        </button>

        <Teleport to="body">
          <div
            v-if="menuOpenId === conversation.conversationId"
            class="cp-menu"
            role="menu"
            :style="menuStyle"
            @click.capture="closeMenu"
          >
            <button class="cp-menu-item" type="button" role="menuitem" @click.stop="$emit('fork', conversation)">
              <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true"><line x1="6" y1="3" x2="6" y2="15"/><circle cx="18" cy="6" r="3"/><circle cx="6" cy="18" r="3"/><path d="M18 9a9 9 0 0 1-9 9"/></svg>
              <span>创建分支</span>
            </button>
            <button class="cp-menu-item" type="button" role="menuitem" @click.stop="$emit('compact', conversation)">
              <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true"><polyline points="4 14 10 14 10 20"/><polyline points="20 10 14 10 14 4"/></svg>
              <span>压缩上下文</span>
            </button>
            <button class="cp-menu-item danger" type="button" role="menuitem" @click.stop="$emit('delete', conversation)">
              <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true"><polyline points="3 6 5 6 21 6"/><path d="M19 6l-1 14a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2L5 6"/><path d="M10 11v6"/><path d="M14 11v6"/></svg>
              <span>删除会话</span>
            </button>
          </div>
        </Teleport>
      </div>

      <button v-if="hiddenCount > 0" class="cp-expand-btn" type="button" @click="expanded = true">
        展开其余 {{ hiddenCount }} 个会话
      </button>
      <button v-else-if="expanded && conversations.length > CONVERSATION_LIST_VISIBLE_LIMIT" class="cp-expand-btn" type="button" @click="expanded = false">
        收起
      </button>

      <div v-if="conversations.length === 0" class="cp-empty">暂无历史会话</div>
    </div>
  </div>
</template>

<script setup>
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import {
  CONVERSATION_LIST_VISIBLE_LIMIT,
  conversationActivityTime,
  formatFullTime,
  formatRelativeTime,
  selectVisibleConversations
} from '@/constants/conversationList.js'

const props = defineProps({
  conversations: { type: Array, default: () => [] },
  currentConversationId: { type: [String, Number], default: null },
  runningConversationId: { type: [String, Number], default: null }
})
defineEmits(['select', 'fork', 'compact', 'delete', 'create'])

const MENU_WIDTH = 148
const MENU_HEIGHT = 112
const MENU_GAP = 4
const CLOCK_TICK_MS = 60 * 1000

const expanded = ref(false)
const menuOpenId = ref(null)
const menuStyle = ref({})
// 相对时间每分钟刷新一次
const now = ref(new Date())
let clockTimer = null

const listState = computed(() => selectVisibleConversations(props.conversations, {
  limit: CONVERSATION_LIST_VISIBLE_LIMIT,
  expanded: expanded.value,
  activeId: props.currentConversationId
}))
const visibleConversations = computed(() => listState.value.visible)
const hiddenCount = computed(() => listState.value.hiddenCount)

function toggleMenu(conversation, event) {
  if (menuOpenId.value === conversation.conversationId) {
    closeMenu()
    return
  }
  // 菜单 teleport 到 body，用 fixed 定位，避免被列表的滚动容器裁切
  const rect = event.currentTarget.getBoundingClientRect()
  const openUp = rect.bottom + MENU_GAP + MENU_HEIGHT > window.innerHeight
  menuStyle.value = {
    left: `${Math.max(MENU_GAP, rect.right - MENU_WIDTH)}px`,
    top: openUp ? `${rect.top - MENU_GAP - MENU_HEIGHT}px` : `${rect.bottom + MENU_GAP}px`,
    width: `${MENU_WIDTH}px`
  }
  menuOpenId.value = conversation.conversationId
}

function closeMenu() {
  menuOpenId.value = null
}

function onDocumentPointerDown(event) {
  if (menuOpenId.value == null) return
  if (event.target.closest?.('.cp-menu, .cp-more-btn')) return
  closeMenu()
}

function onKeydown(event) {
  if (event.key === 'Escape') closeMenu()
}

onMounted(() => {
  document.addEventListener('pointerdown', onDocumentPointerDown)
  document.addEventListener('keydown', onKeydown)
  window.addEventListener('resize', closeMenu)
  clockTimer = setInterval(() => { now.value = new Date() }, CLOCK_TICK_MS)
})

onBeforeUnmount(() => {
  document.removeEventListener('pointerdown', onDocumentPointerDown)
  document.removeEventListener('keydown', onKeydown)
  window.removeEventListener('resize', closeMenu)
  clearInterval(clockTimer)
})
</script>

<style scoped>
.cp-panel {
  display: flex;
  flex-direction: column;
  height: 100%;
  background: var(--bg-sidebar, #ffffff);
  border-right: 1px solid var(--border-light, #e4e4e7);
  user-select: none;
  min-width: 0;
}

.cp-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 12px 10px 6px 14px;
  flex-shrink: 0;
}

.cp-header-title {
  font-size: 13px;
  font-weight: 500;
  color: var(--text-muted, #71717a);
}

.cp-icon-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 26px;
  height: 26px;
  padding: 0;
  border: none;
  border-radius: 6px;
  background: transparent;
  color: var(--text-secondary, #3f3f46);
  cursor: pointer;
  transition: background 0.12s ease, color 0.12s ease;
}

.cp-icon-btn:hover {
  background: var(--bg-hover, #f4f4f5);
  color: var(--text-primary, #09090b);
}

.cp-list {
  flex: 1;
  overflow-y: auto;
  padding: 2px 8px 12px;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.cp-item {
  display: flex;
  align-items: center;
  gap: 6px;
  min-height: 36px;
  padding: 0 8px 0 6px;
  border-radius: 8px;
  cursor: pointer;
  transition: background 0.12s ease;
}

.cp-item:hover,
.cp-item.menu-open {
  background: var(--bg-hover, #f4f4f5);
}

.cp-item.active {
  background: var(--bg-card-subtle, #ececef);
}

.cp-item-lead {
  flex-shrink: 0;
  width: 14px;
  height: 14px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
}

.cp-spinner {
  width: 12px;
  height: 12px;
  border-radius: 50%;
  border: 1.6px solid var(--border-medium, #d4d4d8);
  border-top-color: var(--text-muted, #71717a);
  animation: cp-spin 0.9s linear infinite;
}

@keyframes cp-spin {
  to { transform: rotate(360deg); }
}

@media (prefers-reduced-motion: reduce) {
  .cp-spinner { animation-duration: 2.4s; }
}

.cp-item-title {
  flex: 1;
  min-width: 0;
  font-size: 13.5px;
  color: var(--text-primary, #09090b);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.cp-item-time {
  flex-shrink: 0;
  font-size: 11.5px;
  color: var(--text-muted, #71717a);
  font-variant-numeric: tabular-nums;
}

.cp-more-btn {
  display: none;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  padding: 0;
  border: none;
  border-radius: 5px;
  background: transparent;
  color: var(--text-secondary, #3f3f46);
  cursor: pointer;
}

.cp-more-btn:hover {
  background: rgba(0, 0, 0, 0.06);
}

.cp-item:hover .cp-item-time,
.cp-item.menu-open .cp-item-time,
.cp-item:focus-within .cp-item-time {
  display: none;
}

.cp-item:hover .cp-more-btn,
.cp-item.menu-open .cp-more-btn,
.cp-item:focus-within .cp-more-btn {
  display: inline-flex;
}

.cp-expand-btn {
  align-self: flex-start;
  margin: 4px 0 0 26px;
  padding: 4px 0;
  border: none;
  background: transparent;
  color: var(--text-muted, #71717a);
  font-size: 12.5px;
  cursor: pointer;
}

.cp-expand-btn:hover {
  color: var(--text-primary, #09090b);
}

.cp-empty {
  padding: 32px 12px;
  color: var(--text-muted, #71717a);
  font-size: 12px;
  text-align: center;
}

/* 菜单 teleport 到 body，不受 scoped 父级约束，但 scoped 类名仍然生效 */
.cp-menu {
  position: fixed;
  z-index: 3000;
  box-sizing: border-box;
  padding: 4px;
  border: 1px solid var(--border-light, #e4e4e7);
  border-radius: 8px;
  background: var(--bg-app, #ffffff);
  box-shadow: 0 8px 24px rgba(0, 0, 0, 0.12);
  user-select: none;
}

.cp-menu-item {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  height: 32px;
  padding: 0 10px;
  border: none;
  border-radius: 6px;
  background: transparent;
  color: var(--text-primary, #09090b);
  font-size: 13px;
  text-align: left;
  cursor: pointer;
}

.cp-menu-item:hover {
  background: var(--bg-hover, #f4f4f5);
}

.cp-menu-item.danger {
  color: #dc2626;
}

.cp-menu-item.danger:hover {
  background: rgba(239, 68, 68, 0.1);
}

:global(html[data-theme="dark"] .cp-panel) {
  background: #181b24;
  border-right-color: #2e3547;
}
:global(html[data-theme="dark"] .cp-header-title),
:global(html[data-theme="dark"] .cp-item-time),
:global(html[data-theme="dark"] .cp-expand-btn) {
  color: #8c96a8;
}
:global(html[data-theme="dark"] .cp-icon-btn),
:global(html[data-theme="dark"] .cp-more-btn) {
  color: #a6adc8;
}
:global(html[data-theme="dark"] .cp-icon-btn:hover),
:global(html[data-theme="dark"] .cp-more-btn:hover) {
  background: rgba(255, 255, 255, 0.08);
  color: #ffffff;
}
:global(html[data-theme="dark"] .cp-item:hover),
:global(html[data-theme="dark"] .cp-item.menu-open) {
  background: rgba(255, 255, 255, 0.06);
}
:global(html[data-theme="dark"] .cp-item.active) {
  background: rgba(255, 255, 255, 0.1);
}
:global(html[data-theme="dark"] .cp-item-title) {
  color: #edf1fb;
}
:global(html[data-theme="dark"] .cp-expand-btn:hover) {
  color: #ffffff;
}
:global(html[data-theme="dark"] .cp-spinner) {
  border-color: #3b486d;
  border-top-color: #cdd6f4;
}
:global(html[data-theme="dark"] .cp-menu) {
  background: #202432;
  border-color: #303747;
  box-shadow: 0 8px 24px rgba(0, 0, 0, 0.45);
}
:global(html[data-theme="dark"] .cp-menu-item) {
  color: #edf1fb;
}
:global(html[data-theme="dark"] .cp-menu-item:hover) {
  background: rgba(255, 255, 255, 0.08);
}
:global(html[data-theme="dark"] .cp-menu-item.danger) {
  color: #f87171;
}
</style>
