<script setup>
// 编辑器区顶部的面包屑：`src › components › FileTree.vue`。
//
// 每段可点，点击只在树里做定位（展开并滚动到该路径），不做文件内容跳转。
import { computed } from 'vue'

const props = defineProps({
  path: { type: String, default: '' },
})

const emit = defineEmits(['reveal'])

const segments = computed(() => {
  const parts = String(props.path || '')
    .split('/')
    .filter(Boolean)
  return parts.map((name, index) => ({
    name,
    path: parts.slice(0, index + 1).join('/'),
    isLast: index === parts.length - 1,
  }))
})
</script>

<template>
  <div v-if="segments.length > 0" class="wb-breadcrumbs" aria-label="文件路径">
    <template v-for="(segment, index) in segments" :key="segment.path">
      <span v-if="index > 0" class="wb-breadcrumb-sep" aria-hidden="true">›</span>
      <button
        type="button"
        class="wb-breadcrumb"
        :class="{ 'is-last': segment.isLast }"
        :title="segment.path"
        @click="emit('reveal', segment.path, segment.isLast)"
      >
        {{ segment.name }}
      </button>
    </template>
  </div>
</template>
