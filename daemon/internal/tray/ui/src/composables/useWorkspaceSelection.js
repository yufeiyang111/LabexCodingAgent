// 工作台的工作区选择：候选列表、切换、关闭与「上次打开」的恢复。
//
// 候选 = 云端绑定（/api/status，实时）+ 本地文件夹（/api/workspaces，按需拉）。
// 云端用正 projectId，本地文件夹用负 id：状态刷新只对云端生效，不会把已经选中的
// 本地工作区自动换掉。

import { computed, ref, watch } from 'vue'
import { uiState } from './useDesktopState.js'
import { clearClosedTabs, closeAllTabs } from './useEditor.js'
import {
  loadWorkspaces,
  readStoredWorkspaceId,
  storeWorkspaceId,
  uiOpenFolder,
} from './useOpenFolder.js'
import { sessionUnavailableReason } from './useSession.js'
import { clearWorkspace, selectProject } from './useWorkspace.js'

export function useWorkspaceSelection() {
  const bindings = computed(() =>
    uiState.snapshot && Array.isArray(uiState.snapshot.bindings) ? uiState.snapshot.bindings : [],
  )

  const workspaceOptions = computed(() => {
    const cloudById = new Map()
    for (const item of uiOpenFolder.cloud) {
      cloudById.set(item.projectId, item)
    }
    return [
      ...bindings.value.map((item) => {
        const synced = cloudById.get(item.projectId)
        return {
          id: item.projectId,
          kind: 'cloud',
          name: item.name || '',
          label: `${item.projectId} · ${item.localPath}`,
          path: item.localPath,
          exists: synced ? Boolean(synced.exists) : true,
        }
      }),
      ...uiOpenFolder.local.map((item) => ({
        id: item.id,
        kind: 'local',
        name: item.name || '',
        label: `${item.name} · ${item.path}`,
        path: item.path,
        exists: Boolean(item.exists),
      })),
    ]
  })

  const projectId = ref(null)
  const currentWorkspace = computed(
    () => workspaceOptions.value.find((item) => item.id === projectId.value) || null,
  )
  // 用户主动「关闭文件夹」之后，状态刷新不得把工作区自动选回来。
  const closedByUser = ref(false)

  function chooseProject(id) {
    closedByUser.value = false
    if (projectId.value !== id) clearClosedTabs()
    projectId.value = id
    selectProject(id)
  }

  // selectWorkspace 是「打开文件夹」对话框与菜单栏的入口：切过去并记住它。
  const selectWorkspace = (id) => {
    chooseProject(id)
    storeWorkspaceId(id)
  }

  // closeWorkspace 是「文件 → 关闭文件夹」：清空树与标签，回到空态。
  const closeWorkspace = () => {
    closedByUser.value = true
    projectId.value = null
    clearWorkspace()
    closeAllTabs({ recordClosed: false })
    storeWorkspaceId('')
  }

  // 状态快照每 2 秒刷新一次：只有在没选中工作区、或选中的云端项目已不在绑定列表里时
  // 才重选，否则会把已经展开的目录重置掉。
  watch(bindings, (list) => {
    if (
      uiOpenFolder.loaded &&
      !uiOpenFolder.loading &&
      !sessionUnavailableReason('workspace-read') &&
      list.some(
        (item) =>
          !uiOpenFolder.cloud.some(
            (c) => c.projectId === item.projectId && c.path === item.localPath,
          ),
      )
    ) {
      loadWorkspaces()
    }
    if (closedByUser.value) return
    if (readStoredWorkspaceId() !== '' && !uiOpenFolder.loaded) return
    if (projectId.value !== null) {
      if (projectId.value < 0) return
      if (list.some((item) => item.projectId === projectId.value)) return
    }
    if (list.length === 0) {
      projectId.value = null
      return
    }
    chooseProject(list[0].projectId)
    // 自动选中的也要记住：对话框靠这个 id 高亮当前工作区。
    storeWorkspaceId(list[0].projectId)
  })

  // restoreWorkspace 在挂载时恢复上次打开的工作区；不存在或已失效才退回第一个云端绑定。
  const restoreWorkspace = async () => {
    const stored = readStoredWorkspaceId()
    await loadWorkspaces()
    if (stored !== '') {
      const id = Number(stored)
      if (Number.isFinite(id) && workspaceOptions.value.some((item) => item.id === id)) {
        chooseProject(id)
        return
      }
    }
    const first = bindings.value[0]
    if (first) {
      chooseProject(first.projectId)
      // 退回第一个绑定时也记住它：对话框要靠这个 id 高亮当前工作区。
      storeWorkspaceId(first.projectId)
    }
  }

  return {
    workspaceOptions,
    currentWorkspace,
    projectId,
    chooseProject,
    selectWorkspace,
    closeWorkspace,
    restoreWorkspace,
  }
}
