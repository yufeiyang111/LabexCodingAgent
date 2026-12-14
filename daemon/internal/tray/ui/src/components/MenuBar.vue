<script setup>
// 顶部菜单栏：文件(F) 编辑(E) 选择(S) 查看(V) 转到(G) 帮助(H)。
//
// 不做「运行」「终端」菜单：这两件事本项目没有能力实现，摆空菜单比没有菜单更糟。
// 遵循 VS Code 风格，菜单项不画图标；右侧展示真有监听的快捷键或子菜单箭头。
//
// 面板是 position: fixed 浮层，坐标来自标题的 getBoundingClientRect 并除以
// currentZoom()：根元素有 CSS zoom 时固定定位的 left/top 会被放大。
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { itemsOf, menuActionId, MENU_TITLES } from '../composables/useMenuItems.js'
import { useMenuBar } from '../composables/useMenuBar.js'
import { isMenuItemChecked, runMenuAction } from '../composables/useMenuActions.js'
import { loadWorkspaces, recentFolders, selectWorkspace } from '../composables/useOpenFolder.js'
import { currentZoom } from '../composables/uiZoom.js'

const barRef = ref(null)
const panelStyle = ref({})
const subStyle = ref({})

// 「最近打开」子菜单的数据：最近 5 个本地文件夹；目录不存在的禁用。
const recentItems = () =>
  recentFolders.value.map((folder) => ({
    id: `recent:${folder.id}`,
    label: folder.name,
    title: folder.path,
    disabled: !folder.exists,
    folder,
  }))

const menu = useMenuBar({
  getItems: (menuId) => itemsOf(menuId),
  getSubItems: () => recentItems(),
  onRun: (item) => {
    // 子菜单项直接选中那个本地文件夹；菜单项按 (菜单, 条目) 拼动作 id。
    if (item.folder) return selectWorkspace(item.folder.id, 'local')
    return runMenuAction(menuActionId(menu.state.openId, item.id))
  },
})

const placePanel = (id) => {
  nextTick(() => {
    const bar = barRef.value
    if (!bar) return
    const title = bar.querySelector(`[data-menu-id="${id}"]`)
    if (!title) return
    const rect = title.getBoundingClientRect()
    const zoom = currentZoom()
    panelStyle.value = { left: `${rect.left / zoom}px`, top: `${rect.bottom / zoom}px` }
  })
}

const onTitleClick = (id) => {
  // 「最近打开」的数据来自后端：打开文件菜单时顺手刷新一次。
  if (id === 'file') loadWorkspaces()
  menu.toggle(id)
  if (menu.state.openId === id) placePanel(id)
}

const onTitleEnter = (id) => {
  const wasOpen = menu.state.openId !== ''
  menu.onTitleEnter(id)
  if (wasOpen && menu.state.openId === id) placePanel(id)
}

const onItemClick = (item) => menu.runItem(item)

const onItemEnter = (index) => {
  if (menu.state.submenu === '') menu.state.index = index
}

// 子菜单贴在高亮条目的右侧。
watch(
  () => menu.state.submenu,
  (key) => {
    if (key === '') return
    nextTick(() => {
      const bar = barRef.value
      if (!bar) return
      const item = bar.querySelector('.vsc-menu-panel .vsc-menu-item.is-active')
      if (!item) return
      const rect = item.getBoundingClientRect()
      const zoom = currentZoom()
      subStyle.value = { left: `${rect.right / zoom}px`, top: `${rect.top / zoom}px` }
    })
  },
)

onMounted(() => {
  window.addEventListener('keydown', menu.onKeydown)
  document.addEventListener('mousedown', menu.onDocumentMouseDown)
})

onBeforeUnmount(() => {
  window.removeEventListener('keydown', menu.onKeydown)
  document.removeEventListener('mousedown', menu.onDocumentMouseDown)
})

const hasToggleInMenu = computed(() =>
  itemsOf(menu.state.openId).some((item) => Boolean(item.toggle)),
)

defineExpose({ close: menu.close })
</script>

<template>
  <div ref="barRef" class="vsc-menubar" role="menubar">
    <button
      v-for="title in MENU_TITLES"
      :key="title.id"
      type="button"
      class="vsc-menubar-title"
      :class="{ 'is-open': menu.state.openId === title.id }"
      :data-menu-id="title.id"
      role="menuitem"
      aria-haspopup="menu"
      :aria-expanded="menu.state.openId === title.id ? 'true' : 'false'"
      @click="onTitleClick(title.id)"
      @mouseenter="onTitleEnter(title.id)"
    >
      {{ title.label }}({{ title.mnemonic }})
    </button>

    <div v-if="menu.state.openId !== ''" class="vsc-menu-panel" :style="panelStyle" role="menu">
      <template v-for="(item, index) in itemsOf(menu.state.openId)" :key="`${item.id || 'sep'}-${index}`">
        <div v-if="item.separator" class="vsc-menu-sep" role="separator"></div>
        <button
          v-else
          type="button"
          class="vsc-menu-item"
          :class="{ 'is-active': index === menu.state.index }"
          :role="item.toggle ? 'menuitemcheckbox' : 'menuitem'"
          :aria-checked="item.toggle ? (isMenuItemChecked(menu.state.openId, item.id) ? 'true' : 'false') : undefined"
          :disabled="Boolean(item.disabled)"
          @click="onItemClick(item)"
          @mouseenter="onItemEnter(index)"
        >
          <span class="vsc-menu-main">
            <span v-if="hasToggleInMenu" class="vsc-menu-check" aria-hidden="true">{{
              item.toggle && isMenuItemChecked(menu.state.openId, item.id) ? '✓' : ''
            }}</span>
            <span class="vsc-menu-label">{{ item.label }}</span>
          </span>
          <span v-if="item.accelerator" class="vsc-menu-accel mono">{{ item.accelerator }}</span>
          <span v-else-if="item.submenu" class="vsc-menu-arrow" aria-hidden="true">›</span>
        </button>
      </template>
    </div>

    <div v-if="menu.state.submenu !== ''" class="vsc-menu-panel" :style="subStyle" role="menu">
      <div v-if="recentItems().length === 0" class="vsc-menu-empty">还没有打开过本地文件夹</div>
      <button
        v-for="(item, index) in recentItems()"
        :key="item.id"
        type="button"
        class="vsc-menu-item"
        :class="{ 'is-active': index === menu.state.subIndex }"
        role="menuitem"
        :title="item.title"
        :disabled="item.disabled"
        @click="onItemClick(item)"
      >
        <span class="vsc-menu-label">{{ item.label }}</span>
      </button>
    </div>
  </div>
</template>
