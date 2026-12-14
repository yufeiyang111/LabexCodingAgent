<script setup>
// LabexAgent 品牌徽标：与桌面端主图标（scripts/build-desktop-icon.py）及 Web 端 labexMark.js 同一几何。
const props = defineProps({
  size: { type: Number, default: 32 },
})
</script>

<template>
  <svg
    class="auth-brand-svg"
    viewBox="6 6 116 116"
    :width="props.size"
    :height="props.size"
    fill="none"
    aria-hidden="true"
  >
    <rect class="auth-brand-plate" x="6" y="6" width="116" height="116" rx="28" fill="#0A0A0B" />
    <path d="M64 24L100 44L64 64L28 44Z" fill="#FAFAFA" />
    <path d="M28 44L64 64L64 104L28 84Z" fill="#A1A1AA" />
    <path d="M64 64L100 44L100 84L64 104Z" fill="#52525B" />
  </svg>
</template>
