<script setup>
// Monaco 挂载、语言切换与 model 生命周期。
//
// 编辑器实例只创建一次；标签切换靠 tabId 驱动 editor.setModel——不重建实例，
// 也不用 editor.setValue 切标签：setValue 会清空该 model 的撤销栈，
// 「改 A → 切 B → 切回 A」之后 Ctrl+Z 就撤不回去了。
//
// 实例与 worker 都来自本地的 monacoSetup.js，不在这里再配一次环境或加载器。
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { monaco, THEME_DARK, THEME_LIGHT } from '../composables/monacoSetup.js'
import { useMonacoModels } from '../composables/useMonacoModels.js'
import { editorHost } from '../composables/workbenchBridge.js'

const props = defineProps({
  // 标签的稳定身份（useEditor.js 的 tab.uid），不是路径：重命名后 model 要留着。
  tabId: { type: String, default: '' },
  modelValue: { type: String, default: '' },
  language: { type: String, default: 'plaintext' },
  readOnly: { type: Boolean, default: false },
  openTabIds: { type: Array, default: () => [] },
  tabSize: { type: Number, default: 2 },
  insertSpaces: { type: Boolean, default: true },
})

const emit = defineEmits(['update:modelValue', 'cursor', 'save', 'blur'])

const host = ref(null)
let editor = null
let applyingExternal = false
let themeObserver = null
let currentTabId = ''

const {
  models,
  modelFor,
  syncContent,
  syncLanguage,
  saveViewState,
  restoreViewState,
  disposeExcept,
  disposeAll,
} = useMonacoModels()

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
  currentTabId = props.tabId
  editor = monaco.editor.create(host.value, {
    model: modelFor(props.tabId, props.modelValue, props.language),
    readOnly: props.readOnly,
    theme: currentTheme(),
    automaticLayout: true,
    minimap: { enabled: false },
    scrollBeyondLastLine: false,
    fontFamily: "Consolas, 'Courier New', monospace",
    fontSize: 14,
    // Monaco 的 lineHeight 单位是像素：14px 字号配 1.5 倍行高。
    lineHeight: 21,
    tabSize: props.tabSize,
    insertSpaces: props.insertSpaces,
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

// 切标签：存好上一个标签的 view state，换 model，再把新标签的 view state 还原。
// 撤销栈在 model 上，光标与滚动位置在 view state 里，两边都要跟着标签走。
watch(
  () => props.tabId,
  (tabId) => {
    if (!editor || tabId === currentTabId) return
    saveViewState(currentTabId, editor)
    currentTabId = tabId
    editor.setModel(modelFor(tabId, props.modelValue, props.language))
    restoreViewState(tabId, editor)
    // 新标签没有 view state 时 setModel 不一定触发 onDidChangeCursorPosition，
    // 状态栏的光标行列会停在上一个标签上，这里显式同步一次。
    const position = editor.getPosition()
    if (position) emit('cursor', position.lineNumber, position.column)
  },
)

// 外部内容变化（轮询刷新）：只在内容真的变了时替换。
watch(
  () => props.modelValue,
  (value) => {
    if (!editor) return
    applyingExternal = true
    try {
      syncContent(props.tabId, value)
    } finally {
      applyingExternal = false
    }
  },
)

watch(
  () => props.language,
  (language) => {
    syncLanguage(props.tabId, language)
  },
)

watch(
  () => props.readOnly,
  (readOnly) => {
    if (editor) editor.updateOptions({ readOnly })
  },
)

watch(
  () => [props.tabSize, props.insertSpaces],
  ([tabSize, insertSpaces]) => {
    if (editor) editor.updateOptions({ tabSize, insertSpaces })
  },
)

// 关掉的标签必须 dispose model，否则泄漏。
watch(
  () => props.openTabIds.join('\u0000'),
  () => {
    if (!editor) return
    const open = new Set(props.openTabIds)
    const attached = editor.getModel()
    // 正挂在编辑器上的 model 即将被释放时先摘下来，避免继续操作已释放的 model。
    for (const tabId of [...models.keys()]) {
      if (!open.has(tabId) && models.get(tabId) === attached) {
        editor.setModel(null)
        break
      }
    }
    disposeExcept(props.openTabIds)
  },
)

// revealLine 供状态栏「跳转到行」用。
const revealLine = (line) => {
  if (!editor) return
  const model = editor.getModel()
  if (!model) return
  const target = Math.min(Math.max(1, Math.floor(Number(line) || 1)), model.getLineCount())
  editor.setPosition({ lineNumber: target, column: 1 })
  editor.revealLineInCenter(target)
  editor.focus()
}

const focusEditor = () => {
  if (editor) editor.focus()
}

// trigger 给菜单栏的「编辑 / 选择」用：editor.trigger 先查 action 再退回 command，
// 所以 undo / redo / 全选 / 剪贴板 / 查找这些 id 都能直接用。
const trigger = (source, id, payload) => {
  if (editor) editor.trigger(source, id, payload)
}

defineExpose({ revealLine, focusEditor, trigger })

// 自己登记进 workbenchBridge：菜单栏在 App.vue 里，拿不到这个 v-if 挂载的组件。
onMounted(() => {
  editorHost.value = { trigger }
})

onBeforeUnmount(() => {
  editorHost.value = null
  window.removeEventListener('keydown', onKeydown)
  if (themeObserver) themeObserver.disconnect()
  themeObserver = null
  if (editor) {
    editor.setModel(null)
    editor.dispose()
  }
  disposeAll()
  editor = null
})
</script>

<template>
  <div ref="host" class="wb-editor"></div>
</template>
