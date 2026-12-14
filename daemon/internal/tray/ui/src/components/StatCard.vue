<script setup>
// 数字卡片：看板顶部的关键指标。
//
// 图标 + 数值 + 说明三行：纯数字卡片排成一行时很难扫读，
// 图标给出「这是哪一类指标」的第一眼线索。
import { computed } from 'vue'
import AppIcon from './icons/AppIcon.vue'

const props = defineProps({
  label: { type: String, required: true },
  value: { type: String, required: true },
  note: { type: String, default: '' },
  // icons.js 里的图标名；缺省不画图标（不给一个空方块）。
  icon: { type: String, default: '' },
  // 数值的语气：normal / warn / danger，只影响数字颜色。
  tone: { type: String, default: 'normal' },
})

const toneClass = computed(() => `is-${props.tone}`)
</script>

<template>
  <div class="stat-card">
    <span class="stat-head">
      <AppIcon v-if="icon" :name="icon" />
      <span class="stat-label">{{ label }}</span>
    </span>
    <span class="stat-value" :class="toneClass">{{ value }}</span>
    <span v-if="note" class="stat-note">{{ note }}</span>
  </div>
</template>
