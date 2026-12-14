// Monaco model 生命周期：每个标签一个 model，切标签走 editor.setModel。
//
// 为什么不能用 editor.setValue 切标签：setValue 会清空该 model 的撤销栈，
// 「改 A → 切 B → 切回 A」之后 Ctrl+Z 就撤不回去了。model 自带撤销栈，
// setModel 只是换指针，撤销栈、选区、未保存标记都跟着 model 走。
//
// 光标与滚动位置不在 model 上（view state 属于编辑器实例），所以另外按 tabId
// 存 editor.saveViewState() 的结果，切回来时 restoreViewState。
import { monaco } from './monacoSetup.js'

export function useMonacoModels() {
  // tabId -> ITextModel
  const models = new Map()
  // tabId -> ICodeEditorViewState
  const viewStates = new Map()

  // modelFor 按 tabId 取（或建）model。content / language 只在首次创建时用。
  const modelFor = (tabId, content, language) => {
    let model = models.get(tabId)
    if (!model) {
      model = monaco.editor.createModel(content, language)
      models.set(tabId, model)
    }
    return model
  }

  // syncContent 把外部内容写进 model（轮询刷新、外部替换）。
  // 只在内容真的变了时写：没变就写会打断撤销栈，也会让光标跳回开头。
  const syncContent = (tabId, content) => {
    const model = models.get(tabId)
    if (!model || model.getValue() === content) return false
    model.setValue(content)
    return true
  }

  const syncLanguage = (tabId, language) => {
    const model = models.get(tabId)
    if (model) monaco.editor.setModelLanguage(model, language)
  }

  const saveViewState = (tabId, editor) => {
    if (!editor) return
    viewStates.set(tabId, editor.saveViewState())
  }

  // restoreViewState 还原 view state；没有记录时返回 false。
  //
  // 返回值是「这个标签在这次运行里有没有自己的视图状态」的判据：
  // MonacoHost 靠它决定要不要按落盘的光标落位。
  const restoreViewState = (tabId, editor) => {
    if (!editor) return false
    const state = viewStates.get(tabId)
    if (!state) return false
    editor.restoreViewState(state)
    return true
  }

  const dispose = (tabId) => {
    const model = models.get(tabId)
    if (model) {
      model.dispose()
      models.delete(tabId)
    }
    viewStates.delete(tabId)
  }

  // disposeExcept 关掉已经不在标签列表里的 model，防止泄漏。
  const disposeExcept = (openTabIds) => {
    const keep = new Set(openTabIds)
    for (const tabId of [...models.keys()]) {
      if (!keep.has(tabId)) dispose(tabId)
    }
  }

  const disposeAll = () => {
    for (const model of models.values()) model.dispose()
    models.clear()
    viewStates.clear()
  }

  return {
    models,
    modelFor,
    syncContent,
    syncLanguage,
    saveViewState,
    restoreViewState,
    dispose,
    disposeExcept,
    disposeAll,
  }
}
