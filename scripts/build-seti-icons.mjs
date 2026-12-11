// 一次性脚本：从本机 VS Code 安装里取 Seti 图标资产，生成映射表。
//
// 用法：node scripts/build-seti-icons.mjs [vscodeRoot]
//   vscodeRoot 默认是 %LOCALAPPDATA%\Programs\Microsoft VS Code。
//
// 产物：
//   daemon/internal/tray/ui/src/assets/seti/seti.woff            图标字体
//   daemon/internal/tray/ui/src/assets/seti/folder*.svg          VS Code 自带文件夹图形
//   daemon/internal/tray/ui/src/components/icons/setiGlyphs.js   扩展名 / 文件名 / 语言 id 映射
//
// 资产来源与许可证见 daemon/internal/tray/ui/src/assets/seti/README.md。
// 提交进仓库是为了以后 VS Code 升级后能一条命令重新生成。
import { copyFileSync, mkdirSync, readFileSync, readdirSync, writeFileSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { languageForPath } from '../daemon/internal/tray/ui/src/composables/languages.js'

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..')
const uiRoot = path.join(repoRoot, 'daemon', 'internal', 'tray', 'ui', 'src')
const assetsDir = path.join(uiRoot, 'assets', 'seti')
const glyphPath = path.join(uiRoot, 'components', 'icons', 'setiGlyphs.js')

const vsRoot =
  process.argv[2] || path.join(process.env.LOCALAPPDATA || '', 'Programs', 'Microsoft VS Code')

// VS Code 的 resources/app 目录名带哈希，每台机器不同，所以递归找文件而不是拼路径。
function findFile(root, name, depth = 0) {
  if (depth > 8) return ''
  let entries
  try {
    entries = readdirSync(root, { withFileTypes: true })
  } catch (_) {
    return ''
  }
  for (const entry of entries) {
    const full = path.join(root, entry.name)
    if (entry.isDirectory()) {
      if (entry.name === 'node_modules') continue
      const hit = findFile(full, name, depth + 1)
      if (hit) return hit
      continue
    }
    if (entry.name === name) return full
  }
  return ''
}

const required = [
  'vs-seti-icon-theme.json',
  'seti.woff',
  'folder-dark.svg',
  'folder-light.svg',
  'folder-open-dark.svg',
  'folder-open-light.svg',
]
const found = {}
for (const name of required) {
  const hit = findFile(vsRoot, name)
  if (!hit) {
    console.error(`在 ${vsRoot} 下找不到 ${name}；请传入 VS Code 安装根目录`)
    process.exit(1)
  }
  found[name] = hit
}

const theme = JSON.parse(readFileSync(found['vs-seti-icon-theme.json'], 'utf8'))
const definitions = theme.iconDefinitions || {}

// parseGlyph 把 "\\E001" 这样的 fontCharacter 解析成码点。
const parseGlyph = (definition) => {
  if (!definition || typeof definition.fontCharacter !== 'string') return null
  const hex = definition.fontCharacter.replace(/^\\/, '')
  const code = Number.parseInt(hex, 16)
  if (!Number.isFinite(code)) return null
  return code
}

const colorOf = (definition) =>
  definition && typeof definition.fontColor === 'string' ? definition.fontColor : ''

// tuple 取 [码点, 深色色值, 浅色色值]；浅色来自主题 JSON 的 light 段。
const tuple = (iconName, lightIconName) => {
  const dark = definitions[iconName]
  const code = parseGlyph(dark)
  if (code === null) return null
  const light = lightIconName ? definitions[lightIconName] : null
  return [code, colorOf(dark), colorOf(light || dark)]
}

const buildMap = (darkMap, lightMap) => {
  const out = []
  for (const [key, iconName] of Object.entries(darkMap || {})) {
    const lightName = lightMap && lightMap[key] ? lightMap[key] : ''
    const value = tuple(iconName, lightName)
    if (value) out.push([key, value])
  }
  out.sort((a, b) => (a[0] < b[0] ? -1 : a[0] > b[0] ? 1 : 0))
  return out
}

const light = theme.light || {}
const byExt = buildMap(theme.fileExtensions, light.fileExtensions)
const byName = buildMap(theme.fileNames, light.fileNames)
const byLang = buildMap(theme.languageIds, light.languageIds)
const defaultTuple = tuple(theme.file || '_default', light.file || '_default_light')

if (!defaultTuple) {
  console.error('主题 JSON 里没有默认文件图标定义')
  process.exit(1)
}

// VS Code 把常见语言（go / js / ts / json / md / css / py / java / yaml / html …）
// 只写进 languageIds，不写进 fileExtensions；桌面端是按扩展名查表的，所以这里按
// 「扩展名 → 语言 id → 图标」补齐。语言 id 取自 languages.js，Monaco 与 VS Code
// 命名不同的地方用 LANGUAGE_ALIASES 对齐。没有图标的类型（如 txt）落默认图标，
// 与 VS Code 的显示一致。
const DERIVED_EXTENSIONS = [
  'go', 'js', 'mjs', 'cjs', 'ts', 'json', 'md', 'css', 'scss',
  'html', 'py', 'java', 'yml', 'yaml', 'sh', 'sql', 'xml', 'txt',
]
const LANGUAGE_ALIASES = { shell: 'shellscript' }

const knownExt = new Set(byExt.map(([key]) => key))
for (const ext of DERIVED_EXTENSIONS) {
  if (knownExt.has(ext)) continue
  const language = LANGUAGE_ALIASES[languageForPath(`x.${ext}`)] || languageForPath(`x.${ext}`)
  const iconName = (theme.languageIds || {})[language]
  const lightIconName = (light.languageIds || {})[language]
  byExt.push([ext, iconName ? tuple(iconName, lightIconName) : defaultTuple])
  knownExt.add(ext)
}
byExt.sort((a, b) => (a[0] < b[0] ? -1 : a[0] > b[0] ? 1 : 0))

const formatValue = (value) =>
  `[0x${value[0].toString(16).toUpperCase()}, '${value[1]}', '${value[2]}']`

// 每行 4 条：一条一行会直接撞 400 行门禁。
const PER_LINE = 4
const renderMap = (entries) => {
  const lines = []
  for (let i = 0; i < entries.length; i += PER_LINE) {
    const chunk = entries.slice(i, i + PER_LINE)
    lines.push('  ' + chunk.map(([key, value]) => `'${key}': ${formatValue(value)},`).join(' '))
  }
  return lines.join('\n')
}

const header = `// 由 scripts/build-seti-icons.mjs 生成，不要手改。
//
// 来源：VS Code 内置 theme-seti 扩展的 vs-seti-icon-theme.json
//       （Seti UI，https://github.com/jesseweed/seti-ui，${theme.version || '版本未知'}）
// 生成命令：node scripts/build-seti-icons.mjs
// 许可证：MIT，Copyright (c) 2014 Jesse Weed；全文见 assets/seti/LICENSE.txt
//
// 每个值是 [charCode, 深色主题色, 浅色主题色]：
//   charCode 是 seti.woff 私有区码点，渲染时用 String.fromCharCode；
//   浅色主题色来自主题 JSON 的 light 段，没有时与深色相同。
//
// SETI_BY_EXT 里不属于主题 JSON fileExtensions 的条目是按 languageIds 补齐的
// （VS Code 把常见语言只写进 languageIds）；没有图标的类型落默认图标。
`

const body = [
  header,
  `export const SETI_BY_EXT = {\n${renderMap(byExt)}\n}`,
  `export const SETI_BY_NAME = {\n${renderMap(byName)}\n}`,
  `export const SETI_BY_LANG = {\n${renderMap(byLang)}\n}`,
  `export const SETI_DEFAULT = ${formatValue(defaultTuple)}`,
  '',
].join('\n')

mkdirSync(assetsDir, { recursive: true })
writeFileSync(glyphPath, body)

for (const name of ['seti.woff', 'folder-dark.svg', 'folder-light.svg', 'folder-open-dark.svg', 'folder-open-light.svg']) {
  copyFileSync(found[name], path.join(assetsDir, name))
}

console.log(`生成 ${path.relative(repoRoot, glyphPath)}：${byExt.length} 扩展名 / ${byName.length} 文件名 / ${byLang.length} 语言 id`)
console.log(`复制 5 个资产到 ${path.relative(repoRoot, assetsDir)}`)
console.log(`行数：${body.split('\n').length}`)
