import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

// 产物由 daemon 的 //go:embed ui/dist 打进二进制，页面由 http://127.0.0.1:<port>/ 提供。
// base 用相对路径，避免产物里出现指向文件系统根的绝对引用。
export default defineConfig({
  base: './',
  plugins: [vue()],
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    // 页面只在本机回环访问，不需要 source map；留着只会让 embed 的体积变大。
    sourcemap: false,
    // CSP 是 default-src 'self'，不能有内联脚本。Vite 默认不注入内联脚本，
    // 这里显式关掉 modulepreload 的内联 polyfill，确保产物里没有 inline <script>。
    modulePreload: { polyfill: false },
  },
})
