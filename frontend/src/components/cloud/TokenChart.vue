<template>
  <div class="token-chart" v-if="totalTokens > 0">
    <div class="token-header" @click="open = !open">
      <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="#8b5cf6" stroke-width="2">
        <path d="M12 2v20M17 5H9.5a3.5 3.5 0 0 0 0 7h5a3.5 3.5 0 0 1 0 7H6"/>
      </svg>
      <span class="token-title">Token 消耗</span>
      <span class="token-total">{{ formatNumber(totalTokens) }}</span>
      <svg width="10" height="10" viewBox="0 0 24 24" fill="none" stroke="#9ca3af" stroke-width="2"
        :style="{ transform: open ? 'rotate(180deg)' : '' }">
        <polyline points="6 9 12 15 18 9"/>
      </svg>
    </div>
    <Transition name="tc-slide">
      <div v-if="open" class="token-body">
        <div class="token-stats">
          <div class="token-stat">
            <span class="stat-label">输入</span>
            <span class="stat-value prompt">{{ formatNumber(promptTokens) }}</span>
          </div>
          <div class="token-stat">
            <span class="stat-label">输出</span>
            <span class="stat-value completion">{{ formatNumber(completionTokens) }}</span>
          </div>
          <div class="token-stat">
            <span class="stat-label">调用</span>
            <span class="stat-value calls">{{ callCount }}</span>
          </div>
        </div>
        <div ref="chartRef" class="token-echart"></div>
        <div class="token-bar">
          <div class="bar-segment prompt" :style="{ width: promptPct + '%' }"></div>
          <div class="bar-segment completion" :style="{ width: completionPct + '%' }"></div>
        </div>
        <div class="token-legend">
          <span class="legend-item"><span class="legend-dot prompt"></span>输入 {{ promptPct }}%</span>
          <span class="legend-item"><span class="legend-dot completion"></span>输出 {{ completionPct }}%</span>
        </div>
      </div>
    </Transition>
  </div>
</template>

<script setup>
import { ref, computed, watch, onBeforeUnmount, nextTick } from 'vue'
/*
 * echarts 只在用户点开图表时才加载。
 *
 * 这个组件挂在「最后一条 assistant 消息」下面，进入任何有历史的会话都会挂载，
 * 而图表默认是折叠的、DOM 里根本没有容器。静态 import 会让每次进会话都先下载
 * 并解析 1MB 的 echarts，只为渲染一个用户还没点开的按钮。
 */
const loadEcharts = () => import('@/utils/echarts')

const props = defineProps({
  promptTokens: { type: Number, default: 0 },
  completionTokens: { type: Number, default: 0 },
  callCount: { type: Number, default: 0 }
})

const open = ref(false)
const chartRef = ref(null)
let chartInstance = null
let echartsModule = null

const totalTokens = computed(() => props.promptTokens + props.completionTokens)
const promptPct = computed(() => totalTokens.value > 0 ? Math.round(props.promptTokens / totalTokens.value * 100) : 0)
const completionPct = computed(() => 100 - promptPct.value)

function formatNumber(n) {
  if (n >= 1000000) return (n / 1000000).toFixed(1) + 'M'
  if (n >= 1000) return (n / 1000).toFixed(1) + 'K'
  return String(n)
}

async function ensureEcharts() {
  if (!echartsModule) echartsModule = (await loadEcharts()).default
  return echartsModule
}

function initChart() {
  if (!chartRef.value || !echartsModule) return
  if (chartInstance) { chartInstance.dispose() }
  chartInstance = echartsModule.init(chartRef.value)
  chartInstance.setOption({
    tooltip: { trigger: 'item', formatter: '{b}: {c} ({d}%)' },
    series: [{
      type: 'pie',
      radius: ['45%', '70%'],
      center: ['50%', '50%'],
      avoidLabelOverlap: false,
      itemStyle: { borderRadius: 4, borderColor: '#fff', borderWidth: 2 },
      label: { show: false },
      emphasis: { label: { show: true, fontSize: 11, fontWeight: 'bold' } },
      data: [
        { value: props.promptTokens, name: '输入', itemStyle: { color: '#3b82f6' } },
        { value: props.completionTokens, name: '输出', itemStyle: { color: '#10b981' } }
      ]
    }]
  })
}

watch(open, async (val) => {
  if (!val) return
  await ensureEcharts()
  await nextTick()
  if (open.value) initChart()
})

watch(() => [props.promptTokens, props.completionTokens], () => {
  if (open.value && chartInstance) {
    chartInstance.setOption({
      series: [{
        data: [
          { value: props.promptTokens, name: '输入', itemStyle: { color: '#3b82f6' } },
          { value: props.completionTokens, name: '输出', itemStyle: { color: '#10b981' } }
        ]
      }]
    })
  }
})

onBeforeUnmount(() => {
  if (chartInstance) { chartInstance.dispose(); chartInstance = null }
})
</script>

<style scoped>
.token-chart {
  margin: 8px 0;
  border: 1px solid var(--ai-purple-border, #e9d5ff);
  border-radius: 8px;
  overflow: hidden;
  background: var(--ai-bg, #ffffff);
  box-shadow: var(--ai-shadow-sm, 0 1px 3px rgba(0, 0, 0, 0.03));
  transition: all 0.2s cubic-bezier(0.16, 1, 0.3, 1);
}
.token-chart:hover {
  border-color: var(--ai-purple-deep, #d8b4fe);
  box-shadow: var(--ai-shadow-md, 0 4px 16px -2px rgba(15, 23, 42, 0.08));
  transform: translateY(-1px);
}
.token-header {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 8px 12px;
  cursor: pointer;
  font-size: 12px;
  font-weight: 600;
  color: var(--ai-purple-text, #6b21a8);
  user-select: none;
}
.token-title { flex: 1; }
.token-total {
  font-size: 11px;
  color: var(--ai-purple-deep, #a855f7);
  font-weight: 500;
}
.token-body {
  padding: 4px 12px 10px;
}

.tc-slide-enter-active,
.tc-slide-leave-active {
  transition: max-height 0.25s cubic-bezier(0.16, 1, 0.3, 1), opacity 0.2s ease;
  overflow: hidden;
}

.tc-slide-enter-from,
.tc-slide-leave-to {
  max-height: 0;
  opacity: 0;
}

.tc-slide-enter-to,
.tc-slide-leave-from {
  max-height: 600px;
  opacity: 1;
}

.token-stats {
  display: flex;
  gap: 16px;
  margin-bottom: 8px;
}
.token-stat {
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.stat-label {
  font-size: 10px;
  color: var(--ai-text-muted, #9ca3af);
}
.stat-value {
  font-size: 14px;
  font-weight: 700;
}
.stat-value.prompt { color: #3b82f6; }
.stat-value.completion { color: #10b981; }
.stat-value.calls { color: #8b5cf6; }
.token-echart {
  width: 100%;
  height: 120px;
  margin-bottom: 8px;
}
.token-bar {
  height: 6px;
  background: var(--ai-border-strong, #e5e7eb);
  border-radius: 3px;
  display: flex;
  overflow: hidden;
  margin-bottom: 6px;
}
.bar-segment.prompt { background: #3b82f6; }
.bar-segment.completion { background: #10b981; }
.token-legend {
  display: flex;
  gap: 12px;
}
.legend-item {
  display: flex;
  align-items: center;
  gap: 4px;
  font-size: 10px;
  color: var(--ai-text-muted, #6b7280);
}
.legend-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
}
.legend-dot.prompt { background: #3b82f6; }
.legend-dot.completion { background: #10b981; }

/* 暗色主题增强 */
:root[data-theme='dark'] .token-chart {
  background: #1e1e2e;
  border-color: #313244;
}
:root[data-theme='dark'] .token-header {
  color: #c4b5fd;
}
:root[data-theme='dark'] .token-total {
  color: #a78bfa;
}
:root[data-theme='dark'] .stat-label,
:root[data-theme='dark'] .legend-item {
  color: #a6adc8;
}
:root[data-theme='dark'] .token-bar {
  background: #313244;
}
</style>
