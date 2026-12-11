<script setup>
// Monaco 挂载与语言切换。
//
// 编辑器实例只创建一次，标签切换靠 modelValue / language 驱动，不重建实例：
// 重建会丢撤销栈与滚动位置。实例与 worker 都来自本地的 monacoSetup.js，
// 不在这里再配一次环境或加载器。
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { monaco, THEME_DARK, THEME_LIGHT } from '../composables/monacoSetup.js'

const props = defineProps({
  modelValue: { type: String, default: '' },
  language: { type: String, default: 'plaintext' },
  readOnly: { type: Boolean, default: false },
})

const emit = defineEmits(['update:modelValue', 'cursor', 'save', 'blur'])

const host = ref(null)
let editor = null
let applyingExternal = false
let themeObserver = null

// 主题跟随页面的 data-theme / 系统偏好：侧边栏切换主题写的是 <html data-theme>，
// 这里只读它，不另开一条主题通道。主题名来自 monacoSetup.js 的 defineTheme，
// 背景与外壳的 --vsc-editor-bg 一致，切过去不会看到编辑器比周围亮一块或暗一块。
const currentTheme = () => {
  const attr = document.documentElement.getAttribute('data-theme')
  const prefersDark = Boolean(
    window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches,
  )
  const dark = attr ? attr === 'dark' : prefersDark
  return dark ? THEME_DARK : THEME_LIGHT
}

const applyTheme = () => {
  if (editor) monaco.editor.setTheme(currentTheme())
}

// Ctrl+S 在编辑器外（焦点在文件树或标签条）也要能保存，所以另挂一个全局监听。
const onKeydown = (event) => {
  if (!(event.ctrlKey || event.metaKey) || event.key.toLowerCase() !== 's') return
  event.preventDefault()
  emit('save')
}

onMounted(() => {
  editor = monaco.editor.create(host.value, {
    value: props.modelValue,
    language: props.language,
    readOnly: props.readOnly,
    theme: currentTheme(),
    automaticLayout: true,
    minimap: { enabled: false },
    scrollBeyondLastLine: false,
    fontFamily: "Consolas, 'Courier New', monospace",
    fontSize: 14,
    // Monaco 的 lineHeight 单位是像素：14px 字号配 1.5 倍行高。
    lineHeight: 21,
    tabSize: 2,
  })

  editor.onDidChangeModelContent(() => {
    if (applyingExternal) return
    emit('update:modelValue', editor.getValue())
  })
  editor.onDidChangeCursorPosition((event) => {
    emit('cursor', event.position.lineNumber, event.position.column)
  })
  editor.onDidBlurEditorText(() => emit('blur'))
  editor.addCommand(monaco.KeyMod.CtrlCmd | monaco.KeyCode.KeyS, () => emit('save'))

  window.addEventListener('keydown', onKeydown)
  themeObserver = new MutationObserver(applyTheme)
  themeObserver.observe(document.documentElement, {
    attributes: true,
    attributeFilter: ['data-theme'],
  })
})

watch(
  () => props.modelValue,
  (value) => {
    if (!editor || editor.getValue() === value) return
    // 外部替换内容（切标签、轮询刷新）时保留光标与滚动位置。
    applyingExternal = true
    try {
      const position = editor.getPosition()
      const scrollTop = editor.getScrollTop()
      editor.setValue(value)
      if (position) editor.setPosition(position)
      editor.setScrollTop(scrollTop)
    } finally {
      applyingExternal = false
    }
  },
)

watch(
  () => props.language,
  (language) => {
    const model = editor ? editor.getModel() : null
    if (model) monaco.editor.setModelLanguage(model, language)
  },
)

watch(
  () => props.readOnly,
  (readOnly) => {
    if (editor) editor.updateOptions({ readOnly })
  },
)

onBeforeUnmount(() => {
  window.removeEventListener('keydown', onKeydown)
  if (themeObserver) themeObserver.disconnect()
  themeObserver = null
  if (editor) {
    const model = editor.getModel()
    editor.dispose()
    if (model) model.dispose()
  }
  editor = null
})
</script>

<template>
  <div ref="host" class="wb-editor"></div>
</template>
