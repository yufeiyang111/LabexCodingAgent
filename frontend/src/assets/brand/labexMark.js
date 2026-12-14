/**
 * 品牌标记的几何与配色（唯一数据源）。
 *
 * 与桌面端图标生成脚本 scripts/build-desktop-icon.py 保持完全同源几何：
 * 圆角黑底板 (#0A0A0B) + 等距立方体三面 (#FAFAFA / #A1A1AA / #52525B)。
 * Web 组件与站点导出资产（favicon / PWA / 分享图）全部由此单一来源生成。
 */

/** 紧裁后的 viewBox（画布 128×128，四周各留 6 单位边距）。 */
export const BRAND_MARK_VIEWBOX = '6 6 116 116'
/** 原始画布尺寸（站点图标导出用） */
export const BRAND_MARK_CANVAS = 128
export const BRAND_MARK_PADDING = 6

/** 品牌配色 */
export const BRAND_MARK_COLORS = {
  /** 圆角底板：深黑 */
  plate: '#0A0A0B',
  /** 立方体顶面：亮白 */
  top: '#FAFAFA',
  /** 立方体左侧面：中性灰 */
  left: '#A1A1AA',
  /** 立方体右侧面：深灰 */
  right: '#52525B',
  /** 分享图点缀色 */
  accentGreen: '#39D98A',
  accentTeal: '#5EEAD4'
}

/**
 * 图元数组。每条按 `type` 区分：
 *   rect   → 底板
 *   path   → 多边形 / 轮廓路径
 *   circle → 节点
 */
export const BRAND_MARK_SHAPES = [
  { type: 'rect', x: 6, y: 6, width: 116, height: 116, rx: 28, fill: 'plate', role: 'plate' },

  // 等距立方体三面（顶面 / 左侧面 / 右侧面，与桌面端图标坐标完全对齐）
  { type: 'path', d: 'M64 24L100 44L64 64L28 44Z', fill: 'top' },
  { type: 'path', d: 'M28 44L64 64L64 104L28 84Z', fill: 'left' },
  { type: 'path', d: 'M64 64L100 44L100 84L64 104Z', fill: 'right' }
]

/**
 * 生成标准 SVG 源码字符串。
 * 供站点图标导出脚本（favicon / PWA / 分享图）复用同一份几何。
 *
 * @param {{ size?: number, padding?: number }} options
 *        size 省略时输出可缩放的 viewBox 版本；指定时输出固定像素尺寸。
 */
export function buildBrandMarkSvg(options = {}) {
  const { size, padding = BRAND_MARK_PADDING } = options
  const canvas = BRAND_MARK_CANVAS
  const viewBox = padding ? `${padding} ${padding} ${canvas - padding * 2} ${canvas - padding * 2}` : `0 0 ${canvas} ${canvas}`
  const sizeAttrs = size ? ` width="${size}" height="${size}"` : ''
  const c = BRAND_MARK_COLORS

  const body = BRAND_MARK_SHAPES.map(shape => {
    if (shape.type === 'rect') {
      return `  <rect x="${shape.x}" y="${shape.y}" width="${shape.width}" height="${shape.height}" rx="${shape.rx}" fill="${c[shape.fill] || shape.fill}"/>`
    }
    if (shape.type === 'circle') {
      return `  <circle cx="${shape.cx}" cy="${shape.cy}" r="${shape.r}" fill="${c[shape.fill] || shape.fill}"/>`
    }
    const fillAttr = shape.fill ? ` fill="${c[shape.fill] || shape.fill}"` : ''
    const strokeAttr = shape.stroke ? ` stroke="${c[shape.stroke] || shape.stroke}"` : ''
    const widthAttr = shape.strokeWidth ? ` stroke-width="${shape.strokeWidth}"` : ''
    const cap = shape.linecap ? ` stroke-linecap="${shape.linecap}"` : ''
    const join = shape.linejoin ? ` stroke-linejoin="${shape.linejoin}"` : ''
    return `  <path d="${shape.d}"${fillAttr}${strokeAttr}${widthAttr}${cap}${join}/>`
  }).join('\n')

  return `<svg${sizeAttrs} viewBox="${viewBox}" fill="none" xmlns="http://www.w3.org/2000/svg">\n${body}\n</svg>\n`
}
