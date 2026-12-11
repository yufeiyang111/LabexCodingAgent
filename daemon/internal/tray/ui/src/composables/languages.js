// 扩展名 → Monaco 语言 id。
//
// 只覆盖工作区常见类型，其余落 plaintext（设计 §5.2）。没有扩展名的文件
// （Makefile、LICENSE、.gitignore）同样落 plaintext：它们不是「未知语言」，
// 只是没有可推断的语法。

const LANGUAGE_BY_EXTENSION = {
  js: 'javascript',
  mjs: 'javascript',
  cjs: 'javascript',
  ts: 'typescript',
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
//
// 超过任一阈值，Monaco 在创建 model 时就永久关闭语法着色、代码折叠、长行环绕、
// sticky scroll 与光标多选高亮（textModel.js 的注释写明「under no circumstances」）。
// 文件仍可打开、编辑、保存，只是没有颜色。
//
// 这两个数只用于给用户一句解释：没有它，用户看到一片灰只会以为编辑器坏了。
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
