<script setup>
// 累计统计区块：总次数、成功率、累计文件数、平均耗时、耗时分布。
//
// 数据来自 SQLite，跨重启保留；不是「本次运行内」的内存统计。
import { computed } from 'vue'
import AppIcon from './icons/AppIcon.vue'
import TimingChart from './TimingChart.vue'

const props = defineProps({
  stats: { type: Object, default: null },
  error: { type: String, default: '' },
})

const total = computed(() => (props.stats && props.stats.total) || 0)
const succeeded = computed(() => (props.stats && props.stats.succeeded) || 0)
const failed = computed(() => (props.stats && props.stats.failed) || 0)
const files = computed(() => (props.stats && props.stats.totalFiles) || 0)
const avgMs = computed(() => (props.stats && props.stats.avgTotalMs) || 0)

const successRate = computed(() =>
  total.value > 0 ? Math.round((succeeded.value / total.value) * 100) : 0,
)
</script>

<template>
  <section class="card">
    <div class="card-head">
      <h2 class="card-title"><AppIcon name="chart" /><span>累计统计</span></h2>
      <span class="tag-pill mono">持久化</span>
    </div>
    <div v-if="error" class="action-note">统计不可用：{{ error }}</div>
    <div class="meta-grid">
      <div class="meta-item">
        <span class="meta-label">总同步次数</span>
        <span class="meta-value">{{ total }}</span>
      </div>
      <div class="meta-item">
        <span class="meta-label">成功 / 失败</span>
        <span class="meta-value">{{ succeeded }} / {{ failed }}</span>
      </div>
      <div class="meta-item">
        <span class="meta-label">成功率</span>
        <span class="meta-value">{{ successRate }}%</span>
      </div>
      <div class="meta-item">
        <span class="meta-label">累计同步文件数</span>
        <span class="meta-value">{{ files }}</span>
      </div>
      <div class="meta-item">
        <span class="meta-label">平均耗时</span>
        <span class="meta-value">{{ avgMs }} ms</span>
      </div>
    </div>
    <TimingChart :timing="stats && stats.timing" />
  </section>
</template>
