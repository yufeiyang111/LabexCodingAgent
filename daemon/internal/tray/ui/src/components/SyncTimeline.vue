<script setup>
// 同步时间线：最近同步结果列表。
//
// rows 由调用方算好传入——「未知 state 不误报成完成」的判定是契约，
// 放在父组件里统一处理，这个组件只负责渲染。
defineProps({
  rows: { type: Array, default: () => [] },
  emptyText: { type: String, default: '暂无记录。' },
})
</script>

<template>
  <ul class="list">
    <li v-if="rows.length === 0" class="empty-note">{{ emptyText }}</li>
    <li v-for="(row, index) in rows" :key="`${row.title}-${index}`" class="list-row">
      <div>
        <strong>{{ row.title }}</strong>
        <div class="mono">{{ row.detail }}</div>
      </div>
      <span class="tag-pill mono">{{ row.tag }}</span>
    </li>
  </ul>
</template>
