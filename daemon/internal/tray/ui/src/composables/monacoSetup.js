// Monaco 本地实例与 worker 环境。
//
// 不走 CDN：monaco-editor 打包进产物，worker 用 Vite 的 ?worker 出成真实文件
// （构建产物里是 `new Worker(new URL('editor.worker-xxx.js', import.meta.url))`），
// 不生成 blob URL——blob worker 需要放宽 script-src/worker-src，等于给
// 「不加载外联脚本」这条断言开后门。
//
// 这个模块只在浏览器里被 MonacoHost 引用，node --test 不导入它（?worker 后缀
// node 无法解析）；纯逻辑（语言推断）在 languages.js 里单独可测。
import * as monaco from 'monaco-editor'
import editorWorker from 'monaco-editor/editor/editor.worker.js?worker'
import jsonWorker from 'monaco-editor/language/json/json.worker.js?worker'
import cssWorker from 'monaco-editor/language/css/css.worker.js?worker'
import htmlWorker from 'monaco-editor/language/html/html.worker.js?worker'
import tsWorker from 'monaco-editor/language/typescript/ts.worker.js?worker'

const WORKER_BY_LABEL = {
  json: jsonWorker,
  css: cssWorker,
  scss: cssWorker,
  less: cssWorker,
  html: htmlWorker,
  handlebars: htmlWorker,
  razor: htmlWorker,
  typescript: tsWorker,
  javascript: tsWorker,
}

self.MonacoEnvironment = {
  getWorker(_moduleId, label) {
    const WorkerCtor = WORKER_BY_LABEL[label] || editorWorker
    return new WorkerCtor()
  },
}

// 两个主题与外壳配色一致：内置主题的背景色与 --vsc-editor-bg 不同，
// 直接用会看到编辑器区域比周围亮一块或暗一块。
export const THEME_DARK = 'labex-dark'
export const THEME_LIGHT = 'labex-light'

monaco.editor.defineTheme(THEME_DARK, {
  base: 'vs-dark',
  inherit: true,
  rules: [],
  colors: {
    'editor.background': '#1f1f1f',
    'editor.foreground': '#cccccc',
    'editorLineNumber.foreground': '#6e7681',
    'editorLineNumber.activeForeground': '#cccccc',
    'editor.selectionBackground': '#264f78',
    'editor.lineHighlightBackground': '#2a2d2e',
    'editorCursor.foreground': '#aeafad',
    'editorIndentGuide.background1': '#404040',
  },
})

monaco.editor.defineTheme(THEME_LIGHT, {
  base: 'vs',
  inherit: true,
  rules: [],
  colors: {
    'editor.background': '#ffffff',
    'editor.foreground': '#3b3b3b',
    'editorLineNumber.foreground': '#6e7681',
    'editorLineNumber.activeForeground': '#171184',
    'editor.selectionBackground': '#add6ff',
    'editor.lineHighlightBackground': '#f5f5f5',
    'editorCursor.foreground': '#000000',
    'editorIndentGuide.background1': '#d3d3d3',
  },
})

export { monaco }
