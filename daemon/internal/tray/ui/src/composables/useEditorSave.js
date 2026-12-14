// 编辑器标签的自动保存、手动保存、还原与轮询刷新策略。
//
// 从 useEditor.js 拆出保存/轮询策略以保持单文件职责清晰且守住 400 行门禁；
// 对外接口仍由 useEditor.js 统一导出，状态仍共享同一个 state 单例。

import { SESSION_REASONS } from './labels.js'
import { isLargeFile } from './languages.js'
import { fetchFreshFile, isUnauthenticated, pollTabFile, writeFile } from './useEditorIO.js'
import { sessionUnavailableReason, setSessionState } from './useSession.js'

export const AUTOSAVE_IDLE_MS = 1500
export const EDITOR_POLL_MS = 2000

// applyDiskContent 把从磁盘读回的文件内容写进标签并清除脏标记（openFile / poll / revert 共用）。
export function applyDiskContent(tab, data) {
  const content = data.content || ''
  tab.content = content
  tab.savedContent = content
  tab.dirty = false
  tab.saving = false
  tab.saveError = false
  tab.saveMessage = ''
  tab.mtime = data.mtime || tab.mtime || 0
  tab.size = data.size || 0
  tab.largeFile = isLargeFile(content)
}

export function createEditorSaver({ state, findTab, hasReadAccess }) {
  const autosaveTimers = new Map()

  const clearAutosave = (id) => {
    const timer = autosaveTimers.get(id)
    if (timer) {
      clearTimeout(timer)
      autosaveTimers.delete(id)
    }
  }

  // saveTab 立即保存；失败只在标签标红并写状态栏，不重试。
  const saveTab = async (id, { unload = false } = {}) => {
    const tab = findTab(id)
    if (!tab || tab.saving) return
    const reason = sessionUnavailableReason('workspace-write')
    if (reason) {
      tab.saveError = true
      tab.saveMessage = reason
      state.statusMessage = reason
      return
    }
    clearAutosave(id)

    const contentToSave = tab.content
    tab.saving = true
    try {
      const { resp, data, code, message } = await writeFile({
        projectId: tab.projectId,
        path: tab.path,
        content: contentToSave,
        keepalive: unload,
      })
      if (resp.ok) {
        tab.savedContent = contentToSave
        tab.dirty = tab.content !== tab.savedContent
        tab.saveError = false
        tab.saveMessage = ''
        if (data && typeof data.mtime === 'number') tab.mtime = data.mtime
        if (data && typeof data.size === 'number') tab.size = data.size
        state.statusMessage = tab.dirty ? '已保存，新的改动待保存。' : '已保存。'
        return
      }
      if (isUnauthenticated(resp, code)) setSessionState('revoked', [], SESSION_REASONS.revoked)
      tab.saveError = true
      tab.saveMessage = message || `保存失败（HTTP ${resp.status}）`
      state.statusMessage = tab.saveMessage
    } catch (err) {
      tab.saveError = true
      tab.saveMessage = `保存失败：${err.message}`
      state.statusMessage = tab.saveMessage
    } finally {
      tab.saving = false
    }
  }

  const scheduleAutosave = (id) => {
    clearAutosave(id)
    autosaveTimers.set(
      id,
      setTimeout(() => {
        autosaveTimers.delete(id)
        saveTab(id)
      }, AUTOSAVE_IDLE_MS),
    )
  }

  const saveActive = () => {
    const tab = findTab(state.activeId)
    return tab ? saveTab(tab.id) : Promise.resolve()
  }

  const saveAllDirty = ({ unload = false } = {}) =>
    Promise.all(state.tabs.filter((tab) => tab.dirty).map((tab) => saveTab(tab.id, { unload })))

  // revertTab 重新从磁盘读取指定标签内容，丢弃当前编辑并取消待发自动保存。
  const revertTab = async (id) => {
    const tab = findTab(id)
    if (!tab || !hasReadAccess()) return false
    clearAutosave(id)
    state.loading = true
    try {
      const { data, error } = await fetchFreshFile(tab.projectId, tab.path)
      if (!data) {
        state.error = error
        return false
      }
      applyDiskContent(tab, data)
      state.error = ''
      state.statusMessage = `已还原 ${tab.path}`
      return true
    } catch (err) {
      state.error = `无法还原文件：${err.message}`
      return false
    } finally {
      state.loading = false
    }
  }

  // pollActiveFile 轮询当前文件：脏文件跳过，mtime 未变（304）不重绘。
  const pollActiveFile = async () => {
    const tab = findTab(state.activeId)
    if (!tab || tab.dirty || tab.saving) return
    if (sessionUnavailableReason('workspace-read')) return
    try {
      const data = await pollTabFile(tab)
      if (!data || tab.dirty) return
      applyDiskContent(tab, data)
    } catch (_) {
      // 轮询失败不打扰用户：下一轮再试。
    }
  }

  return {
    clearAutosave,
    scheduleAutosave,
    saveTab,
    saveActive,
    saveAllDirty,
    revertTab,
    pollActiveFile,
  }
}
