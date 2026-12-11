<script setup>
// 「帮助 → 关于」面板：daemon 版本、状态目录、界面构建时间。
//
// 三个值都来自真实来源：前两个来自 /api/status，第三个由 vite.config.js 的
// define 注入（构建时刻）。没有注入时如实显示「未知」，不编一个时间。
import { computed } from 'vue'
import { aboutOpen } from '../composables/useMenuActions.js'
import { uiState } from '../composables/useDesktopState.js'

const snapshot = computed(() => uiState.snapshot)
const buildTime = typeof __UI_BUILD_TIME__ === 'string' ? __UI_BUILD_TIME__ : '未知'

const close = () => {
  aboutOpen.value = false
}
</script>

<template>
  <div v-if="aboutOpen" class="vsc-dialog-backdrop" @mousedown.self="close">
    <div class="vsc-dialog vsc-about" role="dialog" aria-label="关于">
      <div class="vsc-dialog-title">关于 LabexAgent 桌面端</div>
      <div class="vsc-about-row">
        <span class="vsc-about-label">daemon 版本</span>
        <span class="mono">{{ (snapshot && snapshot.daemonVersion) || '—' }}</span>
      </div>
      <div class="vsc-about-row">
        <span class="vsc-about-label">状态目录</span>
        <span class="mono">{{ (snapshot && snapshot.stateDir) || '—' }}</span>
      </div>
      <div class="vsc-about-row">
        <span class="vsc-about-label">界面构建时间</span>
        <span class="mono">{{ buildTime }}</span>
      </div>
      <div class="vsc-dialog-actions">
        <button type="button" class="vsc-dialog-button" @click="close">关闭</button>
      </div>
    </div>
  </div>
</template>
