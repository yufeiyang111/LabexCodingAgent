<script setup>
// 数字卡片：看板顶部的四个关键指标。
defineProps({
  label: { type: String, required: true },
  value: { type: String, required: true },
  note: { type: String, default: '' },
})
</script>

<template>
  <div class="stat-card">
    <span class="stat-label">{{ label }}</span>
    <span class="stat-value">{{ value }}</span>
    <span v-if="note" class="stat-note">{{ note }}</span>
  </div>
</template>
