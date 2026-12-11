import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

// 产物由 daemon 的 //go:embed ui/dist 打进二进制，页面由 http://127.0.0.1:<port>/ 提供。
// base 用相对路径，避免产物里出现指向文件系统根的绝对引用。
export default defineConfig({
  base: './',
  plugins: [vue()],
  // 「帮助 → 关于」要显示界面构建时间：构建时刻注入，不编一个固定值。
  define: {
    __UI_BUILD_TIME__: JSON.stringify(new Date().toISOString()),
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    // 不内联小资源：CSP 是 default-src 'self'，data: 图片与字体都会被拦。
    // Seti 字体与文件夹 SVG 必须以同源文件形式产出。
    assetsInlineLimit: 0,
    // 页面只在本机回环访问，不需要 source map；留着只会让 embed 的体积变大。
    sourcemap: false,
    // CSP 是 default-src 'self'，不能有内联脚本。Vite 默认不注入内联脚本，
    // 这里显式关掉 modulepreload 的内联 polyfill，确保产物里没有 inline <script>。
    modulePreload: { polyfill: false },
  },
})
