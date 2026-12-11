// 文件类型图标：按扩展名给形状与颜色。
//
// 全部是内联 SVG 路径，stroke 用 currentColor，颜色通过 style.color 给——
// 不引入图标字体，也不引入 seti 主题包。
//
// 形状按「类别」给，不按扩展名一个一个画：同一类文件长得一样，靠颜色区分。

const FILE_OUTLINE = ['M3.5 1.5h5.5l3.5 3.5v9.5h-9z', 'M9 1.5v3.5h3.5']

export const FILE_SHAPES = {
  // 代码：文件框 + 一对尖括号
  code: [...FILE_OUTLINE, 'M6.8 9L5.3 10.5L6.8 12', 'M9.2 9L10.7 10.5L9.2 12'],
  // 配置：文件框 + 键值两行
  config: [...FILE_OUTLINE, 'M5.5 9.5h2.5', 'M9.5 9.5h1', 'M5.5 11.5h2.5', 'M9.5 11.5h1'],
  // 文档：文件框 + 三行正文
  doc: [...FILE_OUTLINE, 'M5.5 8.5h5', 'M5.5 10.5h5', 'M5.5 12.5h3'],
  // 样式：文件框 + 一个圆
  style: [...FILE_OUTLINE, 'M8 8.2a2.3 2.3 0 1 0 0 4.6 2.3 2.3 0 0 0 0-4.6z'],
  // 图片：文件框 + 山形
  image: [...FILE_OUTLINE, 'M5 12.5l2.2-3.2 1.6 2.2 1.3-1.7 2 2.7'],
  // 其余：只有文件框
  generic: FILE_OUTLINE,
}

const EXT_KIND = {
  go: 'code',
  js: 'code',
  mjs: 'code',
  cjs: 'code',
  ts: 'code',
  py: 'code',
  java: 'code',
  html: 'code',
  htm: 'code',
  json: 'config',
  yml: 'config',
  yaml: 'config',
  md: 'doc',
  markdown: 'doc',
  css: 'style',
  scss: 'style',
  less: 'style',
  png: 'image',
  jpg: 'image',
  jpeg: 'image',
  gif: 'image',
  svg: 'image',
  webp: 'image',
  ico: 'image',
  bmp: 'image',
}

// 颜色只给需求点名的这些扩展名，其余一律灰。
const EXT_COLOR = {
  go: '#519aba', // 青
  js: '#cbcb41', // 黄
  mjs: '#cbcb41',
  cjs: '#cbcb41',
  ts: '#3178c6', // 蓝
  json: '#cbcb41', // 黄
  md: '#7f8c9a', // 蓝灰
  markdown: '#7f8c9a',
  css: '#519bd8', // 蓝
  scss: '#519bd8',
  less: '#519bd8',
  html: '#e37933', // 橙
  htm: '#e37933',
  py: '#3fa7a0', // 蓝绿
  java: '#e05252', // 红
  yml: '#a86fd1', // 紫
  yaml: '#a86fd1',
  png: '#8fb573',
  jpg: '#8fb573',
  jpeg: '#8fb573',
  gif: '#8fb573',
  svg: '#8fb573',
  webp: '#8fb573',
  ico: '#8fb573',
  bmp: '#8fb573',
}

export const DEFAULT_FILE_COLOR = '#8c96a8'

const has = (table, key) => Object.prototype.hasOwnProperty.call(table, key)

export const extensionOf = (path) => {
  const name = String(path || '').split('/').pop() || ''
  const dot = name.lastIndexOf('.')
  if (dot <= 0 || dot === name.length - 1) return ''
  return name.slice(dot + 1).toLowerCase()
}

export const fileIconFor = (path) => {
  const ext = extensionOf(path)
  const kind = has(EXT_KIND, ext) ? EXT_KIND[ext] : 'generic'
  return {
    shape: FILE_SHAPES[kind] || FILE_SHAPES.generic,
    color: has(EXT_COLOR, ext) ? EXT_COLOR[ext] : DEFAULT_FILE_COLOR,
  }
}
