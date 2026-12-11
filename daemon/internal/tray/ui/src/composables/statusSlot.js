// 状态栏右侧插槽的宿主元素。
//
// 状态栏由 App.vue 通栏渲染（三个页面共用），而编辑器状态项归工作台页所有：
// 工作台把 EditorStatusBar Teleport 进这个元素，页面切走时 Teleport 的内容随之卸载。
//
// 用元素而不是选择器作 Teleport 目标：首屏挂载时 App 的 DOM 还没进 document，
// document.querySelector 找不到目标，Teleport 会直接放弃。

import { ref } from 'vue'

export const statusSlotEl = ref(null)
