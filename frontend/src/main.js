import { createApp } from 'vue'
import { createPinia } from 'pinia'
import App from './App.vue'
import router from './router'
import { useThemeStore } from './stores/theme'
import '@/styles/fonts.css'
import '@/styles/tailwind.css'
import '@/styles/global.scss'
import '@/styles/wabi-sabi.scss'
import '@/styles/theme.scss'
import '@/styles/sidebar.scss'

/* ===== Element Plus 按需引入（首屏体积优化）=====
 * - 模板中的 el-* 组件：由 unplugin-vue-components + ElementPlusResolver 在构建期自动按需解析并注入样式；
 * - 命令式 API（ElMessage/ElMessageBox）：仍为静态 import（tree-shaking 后极小），
 *   其样式在此按模块显式引入，避免全量 element-plus/dist/index.css（约 300KB）；
 * - v-loading 指令的样式由 loading 模块提供，CloudSpace / CloudWorkspace / FileExplorerPanel 在用；
 * - 图标不再全量注册：各组件内显式 import 用到的图标组件。
 *
 * 这里只列**入口 chunk 真正会用到**的样式。ElNotification 全仓库没有调用点，
 * 引它的样式等于白下载 3.2KB（notification 的 18 条规则在首屏一个都匹配不到）。
 *
 * message 直接引 theme-chalk 而不是 components/message/style/css：
 * 后者会连带 el-badge.css（Element Plus 认为消息可以带角标），但本项目的 ElMessage
 * 只传字符串，从不渲染角标。base.css 已由 message-box / loading 两条链引入，不受影响。
 */
import 'element-plus/es/components/message-box/style/css'
import 'element-plus/es/components/loading/style/css'
import 'element-plus/theme-chalk/el-message.css'

const app = createApp(App)
const pinia = createPinia()

app.use(pinia)
useThemeStore(pinia).initialize()
app.use(router)
app.mount('#app')