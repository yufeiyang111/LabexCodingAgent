import { shallowRef } from 'vue'

/**
 * 文件类型图标按需加载。
 *
 * 54 个 vscode-icons 内联 SVG 合计约 44 KB（gzip），全部用于文件行行首的装饰图标。
 * 它们原先和 useProjectExport 一起落在工作区的静态模块图里，工作区外壳必须等这
 * 份数据下载、解析完才能挂载。改为第一个文件行渲染时才拉取：外壳与文件树不再
 * 被图标拖住，图标本身晚到几百毫秒。
 */
export const fileIconForRef = shallowRef(null)

let pending = null

/** 幂等：并发调用共享同一个 promise，失败后清空以便下次重试。 */
export function loadFileIcons() {
  if (fileIconForRef.value) return Promise.resolve(fileIconForRef.value)
  if (!pending) {
    pending = import('./fileIcons.js')
      .then(module => {
        fileIconForRef.value = module.fileIconFor
        return module.fileIconFor
      })
      .catch(() => {
        pending = null
        return null
      })
  }
  return pending
}
