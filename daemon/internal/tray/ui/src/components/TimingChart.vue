<script setup>
// 耗时分布：pulling / verifying / applying / journal 四段占比。
//
// timing 为 null 时显示空态——批次一先于 /api/stats 实现，这个组件不能留空白。
import { computed } from 'vue'

const props = defineProps({
  timing: { type: Object, default: null },
})

const SEGMENTS = [
  { key: 'pulling', label: '拉取', color: 'var(--theme-accent)' },
  { key: 'verifying', label: '校验', color: 'var(--theme-success)' },
  { key: 'applying', label: '写盘', color: 'var(--theme-warning)' },
  { key: 'journal', label: '日志', color: 'var(--theme-text-muted)' },
]

const segments = computed(() => {
  const t = props.timing
  if (!t) return []
  return SEGMENTS.map((seg) => ({
    ...seg,
    ratio: typeof t[seg.key] === 'number' ? t[seg.key] : 0,
  })).filter((seg) => seg.ratio > 0)
})

const hasData = computed(() => segments.value.length > 0)
</script>

<template>
  <div v-if="hasData">
    <div class="timing-bar">
      <div
        v-for="seg in segments"
        :key="seg.key"
        class="timing-seg"
        :style="{ width: `${seg.ratio * 100}%`, background: seg.color }"
      />
    </div>
    <div class="timing-legend">
      <span v-for="seg in segments" :key="seg.key" class="timing-legend-item">
        <span class="timing-swatch" :style="{ background: seg.color }"></span>
        {{ seg.label }} {{ Math.round(seg.ratio * 100) }}%
      </span>
    </div>
  </div>
  <div v-else class="empty-note">暂无耗时分布数据。</div>
</template>
