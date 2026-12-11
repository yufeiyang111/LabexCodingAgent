// Seti 图标查找：文件名 → 扩展名链 → 语言 id → 默认。
//
// 映射表在 setiGlyphs.js（由 scripts/build-seti-icons.mjs 生成），这里只做查找。
// 顺序与 VS Code 的图标主题一致：fileNames 先于 fileExtensions，扩展名从最长后缀试到
// 最短（`foo.spec.js` 先试 `spec.js` 再试 `js`）。

import { SETI_BY_EXT, SETI_BY_LANG, SETI_BY_NAME, SETI_DEFAULT } from './setiGlyphs.js'
import { languageForPath } from '../../composables/languages.js'

const has = (table, key) => Object.prototype.hasOwnProperty.call(table, key)

export const baseNameOf = (path) => String(path || '').split('/').pop() || ''

// extensionChainOf 返回从最长到最短的扩展名链：a.spec.js → ['spec.js', 'js']。
export const extensionChainOf = (path) => {
  const name = baseNameOf(path).toLowerCase()
  const parts = name.split('.')
  if (parts.length < 2) return []
  const chain = []
  for (let i = 1; i < parts.length; i += 1) {
    const candidate = parts.slice(i).join('.')
    if (candidate !== '') chain.push(candidate)
  }
  return chain
}

// setiIconFor 返回 { glyph, color }；isDark 决定取深色还是浅色主题色。
// 主题里没有色值的定义（如 _todo）回落到空串，由 CSS 的 currentColor 兜底。
export const setiIconFor = (path, isDark = true) => {
  const name = baseNameOf(path).toLowerCase()
  let tuple = null
  if (name !== '' && has(SETI_BY_NAME, name)) {
    tuple = SETI_BY_NAME[name]
  }
  if (!tuple) {
    for (const ext of extensionChainOf(path)) {
      if (has(SETI_BY_EXT, ext)) {
        tuple = SETI_BY_EXT[ext]
        break
      }
    }
  }
  if (!tuple) {
    const language = languageForPath(path)
    if (language && has(SETI_BY_LANG, language)) tuple = SETI_BY_LANG[language]
  }
  const [charCode, darkColor, lightColor] = tuple || SETI_DEFAULT
  return {
    glyph: String.fromCharCode(charCode),
    color: (isDark ? darkColor : lightColor) || '',
  }
}
