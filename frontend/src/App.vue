<template>
  <router-view />
  <!--
    登录 / 注册弹窗。
    外壳常驻（关闭时 Element Plus 的 overlay 为 display:none，不产生布局与绘制开销），
    但内部真正的认证组件由 AuthModal 以 v-if 控制，仅在用户点击「登录」后挂载、关闭即销毁，
    因此登录 / 注册表单不会随页面常驻渲染。
  -->
  <AuthModal v-if="overlaysReady" />
  <template v-if="isThemeControlsAvailable">
    <ThemeSettingsLauncher />
    <ThemeSettingsDrawer v-if="overlaysReady" />
    <TutorialsLauncher />
  </template>
</template>

<script setup>
import { computed, defineAsyncComponent, onMounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import ThemeSettingsLauncher from '@/components/theme/ThemeSettingsLauncher.vue'
import TutorialsLauncher from '@/components/tutorial/TutorialsLauncher.vue'
import { useAuthModalStore } from '@/stores/authModal'
import { useThemeStore } from '@/stores/theme'

/*
 * 只有「用户主动点开才会出现」的两个表面拆成异步 chunk，其余常驻 UI 保持静态引入。
 *
 * 判据是「首屏是否需要它的像素」：
 * - AuthModal 关闭时只渲染一个注释节点，ThemeSettingsDrawer 关闭时只渲染一个空的 Teleport。
 *   两者在首屏都不产生任何可见内容，却会把 el-dialog / el-input / el-form 的组件与样式、
 *   以及整套登录表单拖进入口 chunk 与入口 CSS。拆出去后入口 JS 与入口 CSS 同时减重。
 * - ThemeSettingsLauncher / TutorialsLauncher 是常驻浮动按钮（非登录页即可见），
 *   改异步会让它们延迟出现，属于可见回退，因此保持静态引入。
 *
 * 光拆 chunk 不够，还必须**推迟挂载**：`defineAsyncComponent` 一旦被模板渲染就会立刻
 * 发起下载，而 Vite 会为动态 import 的 CSS 依赖注入 <link rel=stylesheet>（渲染阻塞）。
 * 实测「拆了但立刻挂载」比不拆更慢：首屏凭空多出 4 个阻塞样式表与 7 个 JS 请求，
 * 在 1.6Mbps 下 LCP 从 7.2s 退化到 12.7s。所以这里用 overlaysReady 把挂载推迟到
 * 首屏资源全部就绪（load 事件）之后的空闲帧。
 */
const AuthModal = defineAsyncComponent(() => import('@/components/auth/AuthModal.vue'))
const ThemeSettingsDrawer = defineAsyncComponent(() => import('@/components/theme/ThemeSettingsDrawer.vue'))

const route = useRoute()
const themeStore = useThemeStore()
const authModal = useAuthModalStore()
const isThemeControlsAvailable = computed(() => route.name !== 'Login')

const overlaysReady = ref(false)
function enableOverlays() {
  overlaysReady.value = true
}

onMounted(() => {
  const schedule = () => {
    if (typeof requestIdleCallback === 'function') requestIdleCallback(enableOverlays, { timeout: 3000 })
    else setTimeout(enableOverlays, 300)
  }
  if (document.readyState === 'complete') schedule()
  else window.addEventListener('load', schedule, { once: true })
})

/*
 * 兜底：用户可能在首屏资源就绪之前就点了「登录」或主题按钮。
 * 这时不能再等 load —— store 的开关先翻转，本次渲染就必须把组件挂上，
 * 否则第一次点击会被吞掉。正常路径下 overlaysReady 早已为 true，这里不会触发额外开销。
 */
watch(
  [() => authModal.visible, () => themeStore.isSettingsOpen],
  ([authOpen, themeOpen]) => {
    if (authOpen || themeOpen) enableOverlays()
  }
)

watch(isThemeControlsAvailable, available => {
  if (!available) themeStore.closeSettings()
}, { immediate: true })
</script>
