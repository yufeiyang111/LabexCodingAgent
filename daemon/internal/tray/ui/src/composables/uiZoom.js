// 界面缩放：根元素的 CSS zoom + localStorage 落盘。
//
// 没有 webFrame（WebView2 不是 Electron），只能用 CSS zoom。两条约束：
//   1. 根元素 zoom 会把 100vh 一起放大，.vsc-app 用 calc(100vh / var(--ui-zoom)) 除回去；
//   2. position: fixed 的 left/top 也会被放大，所以按 clientX/getBoundingClientRect
//      定位的浮层要把坐标除以 currentZoom()。

export const ZOOM_KEY = 'labex-workbench-zoom'

const ZOOM_MIN = 0.5
const ZOOM_MAX = 2
const ZOOM_STEP = 0.1

let zoom = 1

const round1 = (value) => Math.round(value * 10) / 10
const clampZoom = (value) => Math.min(ZOOM_MAX, Math.max(ZOOM_MIN, round1(value)))

const applyZoomToDocument = () => {
  document.documentElement.style.zoom = String(zoom)
  document.documentElement.style.setProperty('--ui-zoom', String(zoom))
}

// currentZoom 给按 clientX/clientY 定位的 fixed 浮层用。
export const currentZoom = () => zoom

export function applyZoom(next) {
  zoom = clampZoom(next)
  applyZoomToDocument()
  try {
    window.localStorage.setItem(ZOOM_KEY, String(zoom))
  } catch (_) {
    // 存不了就不存：缩放只是视图偏好，不该因此报错。
  }
}

// initZoom 读回上次落盘的缩放；没有落盘值时保持 1，不写盘。
export function initZoom() {
  let saved = ''
  try {
    saved = window.localStorage.getItem(ZOOM_KEY) || ''
  } catch (_) {
    saved = ''
  }
  const value = Number.parseFloat(saved)
  zoom = clampZoom(Number.isFinite(value) ? value : 1)
  applyZoomToDocument()
}

export const zoomIn = () => applyZoom(zoom + ZOOM_STEP)
export const zoomOut = () => applyZoom(zoom - ZOOM_STEP)
export const resetZoom = () => applyZoom(1)
