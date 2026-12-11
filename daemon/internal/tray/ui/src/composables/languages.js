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
