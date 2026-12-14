// 扩展名 → Monaco 语言 id，以及状态栏会话内切换可选语言清单。
//
// 只覆盖工作区常见类型，其余落 plaintext（设计 §5.2）。没有扩展名的文件
// （Makefile、LICENSE、.gitignore）同样落 plaintext：它们不是「未知语言」，
// 只是没有可推断的语法。

const LANGUAGE_BY_EXTENSION = {
  js: 'javascript',
  mjs: 'javascript',
  cjs: 'javascript',
  jsx: 'javascript',
  ts: 'typescript',
  tsx: 'typescript',
  vue: 'html',
  json: 'json',
  css: 'css',
  scss: 'scss',
  html: 'html',
  md: 'markdown',
  py: 'python',
  go: 'go',
  java: 'java',
  yml: 'yaml',
  yaml: 'yaml',
  sh: 'shell',
  sql: 'sql',
  xml: 'xml',
  c: 'c',
  h: 'c',
  cpp: 'cpp',
  cc: 'cpp',
  hpp: 'cpp',
  rs: 'rust',
  ini: 'ini',
  txt: 'plaintext',
}

export const LANGUAGE_OPTIONS = [
  { id: 'plaintext', label: 'Plain Text' },
  { id: 'javascript', label: 'JavaScript' },
  { id: 'typescript', label: 'TypeScript' },
  { id: 'html', label: 'HTML / Vue' },
  { id: 'css', label: 'CSS' },
  { id: 'scss', label: 'SCSS' },
  { id: 'json', label: 'JSON' },
  { id: 'markdown', label: 'Markdown' },
  { id: 'python', label: 'Python' },
  { id: 'go', label: 'Go' },
  { id: 'java', label: 'Java' },
  { id: 'c', label: 'C' },
  { id: 'cpp', label: 'C++' },
  { id: 'rust', label: 'Rust' },
  { id: 'yaml', label: 'YAML' },
  { id: 'shell', label: 'Shell' },
  { id: 'sql', label: 'SQL' },
  { id: 'xml', label: 'XML' },
  { id: 'ini', label: 'INI' },
]

export const languageLabel = (id) => {
  const hit = LANGUAGE_OPTIONS.find((item) => item.id === id)
  return hit ? hit.label : String(id || 'Plain Text')
}

export const languageForPath = (path) => {
  const name = String(path || '').split('/').pop() || ''
  const dot = name.lastIndexOf('.')
  if (dot <= 0 || dot === name.length - 1) return 'plaintext'
  const ext = name.slice(dot + 1).toLowerCase()
  return Object.prototype.hasOwnProperty.call(LANGUAGE_BY_EXTENSION, ext)
    ? LANGUAGE_BY_EXTENSION[ext]
    : 'plaintext'
}

// Monaco 的大文件阈值，与 monaco-editor 0.58.0 的 textModel.js 保持一致：
//   LARGE_FILE_SIZE_THRESHOLD      = 20 * 1024 * 1024
//   LARGE_FILE_LINE_COUNT_THRESHOLD = 300 * 1000
export const LARGE_FILE_BYTES = 20 * 1024 * 1024
export const LARGE_FILE_LINES = 300 * 1000

export const isLargeFile = (content) => {
  const text = String(content || '')
  if (text.length > LARGE_FILE_BYTES) return true
  let lines = 1
  for (let i = 0; i < text.length; i += 1) {
    if (text.charCodeAt(i) === 10) {
      lines += 1
      if (lines > LARGE_FILE_LINES) return true
    }
  }
  return false
}
