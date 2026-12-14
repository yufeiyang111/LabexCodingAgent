// 云端项目列表与首次下载管理：登录后经 daemon 拉取、下载即注册成本地文件夹并切换。
//
// 未登录时保持空列表且不造假数据；并发下载由 daemon 侧单飞与前端 transferringIds 双重守卫。

import { reactive, readonly } from 'vue'
import { SESSION_REASONS } from './labels.js'
import { loadAccountState, onAccountChange, uiAccount } from './useAccount.js'
import { loadWorkspaces, selectWorkspace } from './useOpenFolder.js'
import {
  readJSONResponse,
  sessionUnavailableReason,
  setSessionState,
  startJSONPost,
} from './useSession.js'

const state = reactive({
  loaded: false,
  loading: false,
  storageDir: '',
  projects: [],
  transferringIds: {},
  error: '',
})

const isLocalSessionInvalid = (resp, code) =>
  resp.status === 401 ||
  code === 'session_expired' ||
  code === 'session_revoked' ||
  code === 'unauthorized'

export function isProjectTransferring(projectId) {
  return Boolean(state.transferringIds[String(projectId)])
}

export function resetCloudProjects() {
  state.loaded = false
  state.loading = false
  state.storageDir = ''
  state.projects = []
  state.transferringIds = {}
  state.error = ''
}

function setTransferring(projectId, active) {
  const next = { ...state.transferringIds }
  if (active) next[String(projectId)] = true
  else delete next[String(projectId)]
  state.transferringIds = next
}

export async function loadCloudProjects() {
  if (!uiAccount.loggedIn || sessionUnavailableReason('settings')) {
    resetCloudProjects()
    return false
  }
  state.loading = true
  try {
    const resp = await fetch('/api/account/projects', {
      credentials: 'same-origin',
      cache: 'no-store',
    })
    const data = await resp.json().catch(() => null)
    if (!resp.ok || !data) {
      if (isLocalSessionInvalid(resp, data && data.code)) {
        setSessionState('revoked', [], SESSION_REASONS.revoked)
      } else if (data && (data.code === 'account_session_expired' || data.code === 'account_not_logged_in')) {
        resetCloudProjects()
        await loadAccountState()
      } else {
        state.error = (data && data.message) || `读取云端项目失败（HTTP ${resp.status}）`
      }
      return false
    }
    state.projects = Array.isArray(data.projects) ? data.projects : []
    state.storageDir = data.storageDir || ''
    state.loaded = true
    state.error = ''
    return true
  } catch (err) {
    state.error = `读取云端项目失败：${err.message}`
    return false
  } finally {
    state.loading = false
  }
}

export async function openOrDownloadCloudProject(project) {
  if (!project || !project.projectId) return false
  if (isProjectTransferring(project.projectId)) return false
  if (sessionUnavailableReason('settings')) {
    state.error = sessionUnavailableReason('settings')
    return false
  }

  // 已下载：直接确保工作区列表已同步后切到本地文件夹，不再请求导出接口。
  if (project.downloaded && Number(project.localFolderId) < 0) {
    state.error = ''
    await loadWorkspaces()
    return selectWorkspace(project.localFolderId, 'local')
  }

  setTransferring(project.projectId, true)
  state.error = ''
  try {
    const { resp, data, code, message } = await readJSONResponse(
      startJSONPost('/api/account/projects/transfer', { projectId: project.projectId }),
    )
    if (!resp.ok || !data) {
      if (isLocalSessionInvalid(resp, code)) {
        setSessionState('revoked', [], SESSION_REASONS.revoked)
      } else if (code === 'account_session_expired' || code === 'account_not_logged_in') {
        resetCloudProjects()
        await loadAccountState()
      }
      state.error = message || `下载云端项目失败（HTTP ${resp.status}）`
      return false
    }

    const folderId = Number(data.localFolderId)
    state.projects = state.projects.map((item) =>
      item.projectId === project.projectId
        ? { ...item, downloaded: true, localFolderId: folderId, localPath: data.dir || item.localPath }
        : item,
    )
    await loadWorkspaces()
    if (Number.isFinite(folderId) && folderId < 0) {
      return selectWorkspace(folderId, 'local')
    }
    return true
  } catch (err) {
    state.error = `下载云端项目失败：${err.message}`
    return false
  } finally {
    setTransferring(project.projectId, false)
  }
}

onAccountChange((acc) => {
  if (acc && acc.loggedIn) {
    loadCloudProjects()
  } else {
    resetCloudProjects()
  }
})

export const uiCloudProjects = readonly(state)
