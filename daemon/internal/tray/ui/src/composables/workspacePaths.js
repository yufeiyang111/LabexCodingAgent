// 工作区路径的纯函数：树与标签右键菜单共用同一套。
//
// 相对路径一律用正斜杠（后端 /api/workspace/* 的契约），绝对路径用工作区根自己的
// 分隔符——Windows 根是 `D:\work`，硬编码 `/` 会得到 `D:\work/src/main.go` 这种
// 混合分隔符，粘到别处就废了。

export const parentPathOf = (path) => {
  const cut = String(path || '').lastIndexOf('/')
  return cut < 0 ? '' : String(path).slice(0, cut)
}

export const joinPath = (dir, name) => (dir === '' ? name : `${dir}/${name}`)

// basenameOf 取路径末段；空路径（工作区根）没有末段，由调用方换成工作区名。
export const basenameOf = (path) => {
  const trimmed = String(path || '').replace(/[\\/]+$/, '')
  if (trimmed === '') return ''
  const parts = trimmed.split(/[\\/]/).filter(Boolean)
  return parts.length > 0 ? parts[parts.length - 1] : trimmed
}

// separatorOf 用根路径自己的分隔符：Windows 根是 `D:\`，POSIX 根是 `/`。
export const separatorOf = (rootPath) => (String(rootPath || '').includes('\\') ? '\\' : '/')

// absolutePathOf 把工作区内的相对路径拼成绝对路径。
//
// 根目录自身（relPath 为空）就是工作区根，不再拼分隔符。
export const absolutePathOf = (rootPath, relPath) => {
  const root = String(rootPath || '')
  const rel = String(relPath || '')
  if (rel === '') return root
  const sep = separatorOf(root)
  const trimmed = root.replace(/[\\/]+$/, '')
  return `${trimmed}${sep}${rel.split('/').join(sep)}`
}

// copyTextFor 按 mode 生成要写进剪贴板的文本。
//
// mode: 'relative' → `src/main.go`；'absolute' → `D:\work\src\main.go`；
// 'name' → `main.go`，工作区根用工作区名（根没有文件名）。
export const copyTextFor = (mode, { path, rootPath, workspaceName }) => {
  const rel = String(path || '')
  if (mode === 'absolute') return absolutePathOf(rootPath, rel)
  if (mode === 'name') return basenameOf(rel) || String(workspaceName || '')
  return rel
}
