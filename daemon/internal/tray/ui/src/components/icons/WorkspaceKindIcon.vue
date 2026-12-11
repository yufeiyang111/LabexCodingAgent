<script setup>
// 工作区类型图标：云端项目画云朵，本地文件夹画文件夹（24x24 描边）。
defineProps({
  kind: { type: String, default: 'local' },
  size: { type: Number, default: 14 },
})
</script>

<template>
  <svg
    :width="size"
    :height="size"
    viewBox="0 0 24 24"
    fill="none"
    stroke="currentColor"
    stroke-width="1.7"
    stroke-linecap="round"
    stroke-linejoin="round"
    aria-hidden="true"
    focusable="false"
  >
    <path
      v-if="kind === 'cloud'"
      d="M6.5 19a4.5 4.5 0 0 1-.4-8.98A6 6 0 0 1 17.7 11a4 4 0 0 1-.2 8z"
    />
    <path
      v-else
      d="M3 7a1 1 0 0 1 1-1h5l2 2h8a1 1 0 0 1 1 1v9a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1z"
    />
  </svg>
</template>
