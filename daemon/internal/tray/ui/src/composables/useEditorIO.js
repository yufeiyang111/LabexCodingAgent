// 工作台的网络 IO：读文件、写文件、轮询，以及目录管理（mkdir / rename / delete）。
//
// 这里只有请求与响应判定，不持有任何标签状态；状态与保存策略留在 useEditor.js。
// 拆出来是因为 useEditor.js 加上路径改写、缩进记忆之后会超过 400 行门禁。

import { SESSION_REASONS } from './labels.js'
import { readJSONResponse, setSessionState, startJSONPost } from './useSession.js'

export const isUnauthenticated = (resp, code) =>
  resp.status === 401 ||
  code === 'session_expired' ||
  code === 'session_revoked' ||
  code === 'unauthorized'

// fetchFile 读一个文件；带 mtime 时后端可能回 304，此时 notModified 为 true。
export async function fetchFile(projectId, path, mtime) {
  const query = new URLSearchParams({ projectId: String(projectId), path })
  if (mtime) query.set('mtime', String(mtime))
  const resp = await fetch(`/api/workspace/file?${query.toString()}`, {
    credentials: 'same-origin',
    cache: 'no-store',
  })
  if (resp.status === 304) return { notModified: true, resp, data: null }
  const data = await resp.json().catch(() => null)
  return { notModified: false, resp, data }
}

// pollTabFile 拉一次某个标签对应文件的最新内容；304 与失败都返回 null。
export async function pollTabFile(tab) {
  const { notModified, resp, data } = await fetchFile(tab.projectId, tab.path, tab.mtime)
  if (notModified) return null
  const code = data && data.code ? String(data.code) : ''
  if (!resp.ok || !data) {
    if (isUnauthenticated(resp, code)) setSessionState('revoked', [], SESSION_REASONS.revoked)
    return null
  }
  return data
}

// writeFile 写（或新建）一个文件。
//
// create=true 时后端在目标已存在时回 409 file_exists，不静默覆盖；
// keepalive 只给「关闭窗口时把脏文件刷出去」用。
//
// create 只在为真时才进请求体：保存请求保持 {projectId, path, content} 三字段，
// 后端的 Create 缺省即 false。
export async function writeFile({ projectId, path, content, create = false, keepalive = false }) {
  const payload = { projectId, path, content }
  if (create) payload.create = true
  return readJSONResponse(startJSONPost('/api/workspace/file', payload, { keepalive }))
}

const postWorkspaceAction = (endpoint, payload) =>
  readJSONResponse(startJSONPost(endpoint, payload))

export const makeDir = ({ projectId, path }) =>
  postWorkspaceAction('/api/workspace/mkdir', { projectId, path })

export const renamePath = ({ projectId, from, to }) =>
  postWorkspaceAction('/api/workspace/rename', { projectId, from, to })

export const deletePath = ({ projectId, path }) =>
  postWorkspaceAction('/api/workspace/delete', { projectId, path })
