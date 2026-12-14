// 编辑器持久化偏好（wordWrap / minimap / fontSize / renderWhitespace），落盘 localStorage。
//
// 读写与夹取策略集中在当前模块，MonacoHost.vue 只读响应状态并调 editor.updateOptions，
// 不直接碰 localStorage。

import { reactive, readonly } from 'vue'

export const EDITOR_PREFS_KEY = 'labex-workbench-editor-prefs'
export const EDITOR_FONT_SIZE_DEFAULT = 14
export const EDITOR_FONT_SIZE_MIN = 10
export const EDITOR_FONT_SIZE_MAX = 28
export const EDITOR_FONT_SIZE_STEP = 2

export const DEFAULT_EDITOR_PREFS = Object.freeze({
  wordWrap: 'off',
  minimap: false,
  fontSize: EDITOR_FONT_SIZE_DEFAULT,
  renderWhitespace: 'none',
})

const VALID_WORD_WRAP = new Set(['off', 'on'])
const VALID_WHITESPACE = new Set(['none', 'boundary', 'selection', 'all'])

export function clampFontSize(value) {
  const num = Number(value)
  if (!Number.isFinite(num) || num <= 0) return EDITOR_FONT_SIZE_DEFAULT
  return Math.min(EDITOR_FONT_SIZE_MAX, Math.max(EDITOR_FONT_SIZE_MIN, Math.round(num)))
}

export function normalizeEditorPrefs(raw) {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) {
    return { ...DEFAULT_EDITOR_PREFS }
  }
  const wordWrap = VALID_WORD_WRAP.has(raw.wordWrap) ? raw.wordWrap : DEFAULT_EDITOR_PREFS.wordWrap
  const minimap = typeof raw.minimap === 'boolean' ? raw.minimap : DEFAULT_EDITOR_PREFS.minimap
  const fontSize = clampFontSize(raw.fontSize)
  const renderWhitespace = VALID_WHITESPACE.has(raw.renderWhitespace)
    ? raw.renderWhitespace
    : DEFAULT_EDITOR_PREFS.renderWhitespace
  return { wordWrap, minimap, fontSize, renderWhitespace }
}

export function readEditorPrefs(storage) {
  try {
    const raw = storage.getItem(EDITOR_PREFS_KEY)
    if (!raw) return { ...DEFAULT_EDITOR_PREFS }
    return normalizeEditorPrefs(JSON.parse(raw))
  } catch (_) {
    return { ...DEFAULT_EDITOR_PREFS }
  }
}

export function writeEditorPrefs(storage, prefs) {
  try {
    storage.setItem(EDITOR_PREFS_KEY, JSON.stringify(normalizeEditorPrefs(prefs)))
  } catch (_) {
    // 写入失败不影响本次会话内的设置生效。
  }
}

const state = reactive({ ...DEFAULT_EDITOR_PREFS })

export function initEditorPrefs(storage) {
  Object.assign(state, readEditorPrefs(storage))
}

export function updateEditorPrefs(storage, patch) {
  const next = normalizeEditorPrefs({ ...state, ...patch })
  Object.assign(state, next)
  writeEditorPrefs(storage, next)
  return next
}

export const toggleWordWrap = (storage) =>
  updateEditorPrefs(storage, { wordWrap: state.wordWrap === 'on' ? 'off' : 'on' })

export const toggleMinimap = (storage) =>
  updateEditorPrefs(storage, { minimap: !state.minimap })

export const toggleRenderWhitespace = (storage) =>
  updateEditorPrefs(storage, {
    renderWhitespace: state.renderWhitespace === 'none' ? 'all' : 'none',
  })

export const stepEditorFontSize = (storage, delta) =>
  updateEditorPrefs(storage, {
    fontSize: clampFontSize(Math.max(EDITOR_FONT_SIZE_MIN, state.fontSize + delta)),
  })

export const resetEditorFontSize = (storage) =>
  updateEditorPrefs(storage, { fontSize: EDITOR_FONT_SIZE_DEFAULT })

export const uiEditorPrefs = readonly(state)
