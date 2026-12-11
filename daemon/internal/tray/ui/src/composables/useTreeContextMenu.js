// 文件树右键菜单：状态与动作分发。
//
// 动作全部走 useEditorIO 的四个接口（新建文件复用 POST /api/workspace/file 的
// create=true），这里不自己拼请求。删除用就地确认条而不是 window.confirm：
// WebView2 里的原生确认框很丑，而且会阻塞事件循环。

import { reactive } from 'vue'
import { sessionUnavailableReason } from './useSession.js'
import { deletePath, makeDir, renamePath, writeFile } from './useEditorIO.js'
import { currentZoom } from './uiZoom.js'

export const parentPathOf = (path) => {
  const cut = String(path || '').lastIndexOf('/')
  return cut < 0 ? '' : String(path).slice(0, cut)
}

export const joinPath = (dir, name) => (dir === '' ? name : `${dir}/${name}`)

export function useTreeContextMenu({ getProjectId, onRenamed, onDeleted, onCreated, onCopied }) {
  const state = reactive({
    open: false,
    x: 0,
    y: 0,
    // { path, name, isDir }
    target: null,
    // '' | 'newFile' | 'newFolder' | 'rename' | 'delete'
    mode: '',
    draft: '',
    error: '',
    pending: false,
  })

  const close = () => {
    state.open = false
    state.mode = ''
    state.draft = ''
    state.error = ''
    state.pending = false
  }

  const openAt = (event, row) => {
    event.preventDefault()
    // 菜单是 fixed 定位：根元素有 CSS zoom 时 left/top 会被放大，坐标先除以 zoom。
    const zoom = currentZoom()
    state.open = true
    state.x = event.clientX / zoom
    state.y = event.clientY / zoom
    state.target = { path: row.path, name: row.name, isDir: Boolean(row.isDir) }
    state.mode = ''
    state.draft = ''
    state.error = ''
    state.pending = false
  }

  const startMode = (mode) => {
    state.mode = mode
    state.error = ''
    state.draft = mode === 'rename' && state.target ? state.target.name : ''
  }

  const cancel = () => {
    state.mode = ''
    state.draft = ''
    state.error = ''
  }

  const fail = (message) => {
    state.error = message
    state.pending = false
  }

  // copyRelativePath 纯前端：把相对绑定根的路径写进剪贴板。
  const copyRelativePath = async () => {
    if (!state.target) return
    const text = state.target.path
    try {
      await navigator.clipboard.writeText(text)
      if (onCopied) onCopied(text)
      close()
    } catch (err) {
      fail(`复制失败：${err.message}`)
    }
  }

  const submit = async () => {
    const target = state.target
    if (!target || state.pending) return
    const reason = sessionUnavailableReason('workspace-write')
    if (reason) {
      fail(reason)
      return
    }
    const projectId = getProjectId()
    if (projectId === null) {
      fail('尚未选中项目')
      return
    }
    const draft = state.draft.trim()
    if (state.mode !== 'delete' && draft === '') {
      fail('名称不能为空')
      return
    }

    state.pending = true
    state.error = ''
    try {
      if (state.mode === 'newFile') {
        // 新建在目标所在目录里：点是目录就进目录，点是文件就进它的父目录。
        const dir = target.isDir ? target.path : parentPathOf(target.path)
        const path = joinPath(dir, draft)
        const { resp, message } = await writeFile({ projectId, path, content: '', create: true })
        if (!resp.ok) return fail(message)
        if (onCreated) onCreated(path, false)
      } else if (state.mode === 'newFolder') {
        const dir = target.isDir ? target.path : parentPathOf(target.path)
        const path = joinPath(dir, draft)
        const { resp, message } = await makeDir({ projectId, path })
        if (!resp.ok) return fail(message)
        if (onCreated) onCreated(path, true)
      } else if (state.mode === 'rename') {
        const to = joinPath(parentPathOf(target.path), draft)
        const { resp, message } = await renamePath({ projectId, from: target.path, to })
        if (!resp.ok) return fail(message)
        if (onRenamed) onRenamed(target.path, to)
      } else if (state.mode === 'delete') {
        const { resp, message } = await deletePath({ projectId, path: target.path })
        if (!resp.ok) return fail(message)
        if (onDeleted) onDeleted(target.path)
      } else {
        state.pending = false
        return
      }
      close()
    } catch (err) {
      fail(`操作失败：${err.message}`)
    }
  }

  return { state, openAt, close, startMode, cancel, copyRelativePath, submit }
}
