<script setup>
// 12px 加载指示器：内联 SVG 圆环，旋转由 CSS keyframes 驱动（见 vscode-motion.css）。
//
// 不引 SVG 动画库；也不用 border-radius 画圆——工作台外壳的「无圆角」是硬约束，
// 指示器这种非外壳元素不该给那条断言开口子。
</script>

<template>
  <svg
    class="wb-spinner"
    width="12"
    height="12"
    viewBox="0 0 12 12"
    fill="none"
    stroke="currentColor"
    stroke-width="1.5"
    stroke-linecap="round"
    aria-hidden="true"
    focusable="false"
  >
    <circle cx="6" cy="6" r="4.25" stroke-opacity="0.25" />
    <path d="M6 1.75a4.25 4.25 0 0 1 4.25 4.25" />
  </svg>
</template>
