// 工作区筛选与稳定键生成：供 Side Bar 下拉面板与管理对话框共同复用。
import { workspaceLabel } from './labels.js'

// workspaceKey 生成「cloud:<projectId>」或「local:<id>」单选键。
export function workspaceKey(entry, kind) {
  if (!entry) return ''
  const resolvedKind =
    kind ||
    entry.kind ||
    (entry.projectId !== undefined || (typeof entry.id === 'number' && entry.id > 0)
      ? 'cloud'
      : 'local')
  const id = resolvedKind === 'cloud' ? (entry.projectId ?? entry.id) : entry.id
  return id === undefined || id === null ? '' : `${resolvedKind}:${id}`
}

// filterWorkspaces 按名称或路径筛选云端与本地工作区（大小写不敏感）。
export function filterWorkspaces(cloud = [], local = [], query = '') {
  const q = String(query || '').trim().toLowerCase()
  const cloudList = Array.isArray(cloud) ? cloud : []
  const localList = Array.isArray(local) ? local : []
  if (q === '') return { cloud: cloudList, local: localList }

  const matches = (entry, kind) => {
    if (!entry) return false
    const label = workspaceLabel({ ...entry, kind }).toLowerCase()
    const path = String(entry.path || '').toLowerCase()
    const idText = kind === 'cloud' && entry.projectId !== undefined ? String(entry.projectId) : ''
    return label.includes(q) || path.includes(q) || idText.includes(q)
  }

  return {
    cloud: cloudList.filter((item) => matches(item, 'cloud')),
    local: localList.filter((item) => matches(item, 'local')),
  }
}
