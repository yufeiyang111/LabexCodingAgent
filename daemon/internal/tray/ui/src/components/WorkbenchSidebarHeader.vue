<script setup>
// Side Bar 顶部的项目选择器 + 「打开」按钮。
//
// 多工作区时是下拉框，单工作区时是一行路径，没有工作区时只显示「工作台」。
// options 是云端绑定与本地文件夹合并后的列表（WorkbenchView 计算），每一项是
// { id, label, path }；id 为负数表示本地文件夹。
defineProps({
  options: { type: Array, default: () => [] },
  projectId: { type: Number, default: null },
})

const emit = defineEmits(['change', 'open'])
</script>

<template>
  <div class="vsc-sidebar-header">
    <select
      v-if="options.length > 1"
      class="vsc-sidebar-project"
      :value="projectId === null ? '' : projectId"
      @change="emit('change', Number($event.target.value))"
    >
      <option v-for="option in options" :key="option.id" :value="option.id">
        {{ option.label }}
      </option>
    </select>
    <span
      v-else-if="options.length === 1"
      class="vsc-sidebar-path mono"
      :title="options[0].path"
    >
      {{ options[0].path }}
    </span>
    <span v-else>工作台</span>
    <button
      type="button"
      class="vsc-sidebar-open"
      title="打开文件夹"
      @click="emit('open')"
    >
      打开
    </button>
  </div>
</template>
