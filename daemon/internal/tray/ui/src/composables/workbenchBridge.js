// 工作台页与外壳（菜单栏、打开文件夹对话框）之间唯一的接线点。
//
// 只存「当前挂载的工作台页交出来的宿主引用与回调」，不持有任何业务状态：
// 工作台页卸载时清空，调用方必须容忍 null（此时对应菜单项什么也不做）。
// 与 statusSlot.js 同一类东西——外壳要拿到页面里的东西，而页面是 v-if 挂载的。

import { shallowRef } from 'vue'

// editorHost：MonacoHost.vue 暴露的 { trigger(source, id, payload), runAction(id) }。
export const editorHost = shallowRef(null)

// workbenchHost：WorkbenchView.vue 登记的回调集合：
//   toggleSidebar() / quickOpen() / gotoLine() / closeWorkspace() / selectWorkspace(id)
export const workbenchHost = shallowRef(null)
