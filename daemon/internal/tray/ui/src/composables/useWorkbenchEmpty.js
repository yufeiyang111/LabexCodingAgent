// 工作台编辑区空态计算：会话不可用 > 零工作区 > 当前工作区目录不存在 > 正常。
//
// 纯函数 resolveWorkbenchEmpty 可直接在 Node 单测；Vue 视图通过 useWorkbenchEmpty 消费。

import { computed } from 'vue'
import { workspaceLabel } from './labels.js'

export function resolveWorkbenchEmpty({ readReason, workspaceCount, currentWorkspace }) {
  if (readReason) {
    return {
      kind: 'unavailable',
      title: '工作台不可用',
      hint: readReason,
      action: '',
    }
  }
  if (!workspaceCount) {
    return {
      kind: 'empty',
      title: '尚未打开任何文件夹',
      hint: '选一个本地目录，或从云端项目里挑一个已同步的工作区。',
      action: '打开文件夹…',
    }
  }
  if (currentWorkspace && currentWorkspace.exists === false) {
    return {
      kind: 'missing',
      title: '当前工作区的目录不存在',
      hint: `「${workspaceLabel(currentWorkspace)}」指向的目录已被删除或移动：${currentWorkspace.path}`,
      action: '选择其他文件夹…',
    }
  }
  return null
}

export function useWorkbenchEmpty({ readReason, workspaceOptions, currentWorkspace }) {
  return computed(() =>
    resolveWorkbenchEmpty({
      readReason: readReason.value,
      workspaceCount: workspaceOptions.value.length,
      currentWorkspace: currentWorkspace.value,
    }),
  )
}
