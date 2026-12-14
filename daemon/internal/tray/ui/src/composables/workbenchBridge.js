// 工作台页与外壳（菜单栏、命令面板、打开文件夹对话框）之间唯一的接线点。
//
// 只存「当前挂载的工作台页 / 外壳交出来的宿主引用与回调」，不持有任何业务状态：
// 工作台页卸载时清空，调用方必须容忍 null（此时对应菜单项按约定处理）。
// 与 statusSlot.js 同一类东西——外壳要拿到页面里的东西，而页面是 v-if 挂载的。

import { shallowRef } from 'vue'

// editorHost：MonacoHost.vue 暴露的 { trigger(source, id, payload) }。
export const editorHost = shallowRef(null)

// workbenchHost：WorkbenchView.vue 登记的回调集合：
//   toggleSidebar() / openSearch() / quickOpen() / closeQuickOpen() / gotoLine() /
//   closeWorkspace() / selectWorkspace(id) / newFile() / newFolder() / reopenTab()
export const workbenchHost = shallowRef(null)

// appHost：App.vue 登记的全局外壳回调集合：
//   gotoPage(id) / openCommandPalette() / closeCommandPalette() / askConfirm(opts)
export const appHost = shallowRef(null)
