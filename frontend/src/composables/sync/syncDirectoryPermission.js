// 唯一职责：处理 File System Access 目录选择器的读写权限校验与拒绝报错文案。
// 边界：只做权限查询/请求与错误文案归一，不管理同步会话状态或持久化。

export function syncErrorMessage(error) {
  return error instanceof Error ? error.message : String(error)
}

/**
 * 用户取消目录选择是正常操作，不是错误。
 * showDirectoryPicker 在用户点取消时抛出 AbortError / "The user aborted a request"。
 */
export function isDirectoryPickCancelled(error) {
  if (!error) return false
  const name = error.name ?? ''
  const message = syncErrorMessage(error)
  return name === 'AbortError' || /aborted|user cancelled|未选择目录/i.test(message)
}

export function formatDirectoryPickerError(error) {
  const message = syncErrorMessage(error)
  if (error?.name === 'NotAllowedError') {
    return `未获得本地目录读写权限：浏览器拒绝了访问请求，请允许文件编辑权限后重试（${message}）`
  }
  return message
}

export async function ensureReadWritePermission(handle) {
  if (typeof handle?.queryPermission !== 'function') return true
  const state = await handle.queryPermission({ mode: 'readwrite' })
  if (state === 'granted') return true
  const requested = typeof handle.requestPermission === 'function'
    ? await handle.requestPermission({ mode: 'readwrite' })
    : 'denied'
  return requested === 'granted'
}
