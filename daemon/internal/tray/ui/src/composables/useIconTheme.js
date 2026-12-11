// 图标主题：跟随 <html data-theme> 与系统偏好。
//
// 只挂一个 MutationObserver：文件树里每行都有图标，每个实例各挂一个会变成几百个。
// 主题切换由 useDesktopState.toggleTheme 写 data-theme，这里只读。

import { ref } from 'vue'

const readDark = () => {
  if (typeof document === 'undefined') return true
  const attr = document.documentElement.getAttribute('data-theme')
  if (attr) return attr === 'dark'
  return Boolean(
    typeof window !== 'undefined' &&
      window.matchMedia &&
      window.matchMedia('(prefers-color-scheme: dark)').matches,
  )
}

const isDark = ref(readDark())
let started = false

export function useIconTheme() {
  if (!started && typeof document !== 'undefined' && typeof MutationObserver !== 'undefined') {
    started = true
    new MutationObserver(() => {
      isDark.value = readDark()
    }).observe(document.documentElement, {
      attributes: true,
      attributeFilter: ['data-theme'],
    })
  }
  return isDark
}
