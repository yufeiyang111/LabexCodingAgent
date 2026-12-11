<script setup>
// Side Bar 顶部的项目选择器。
//
// 多绑定时是下拉框，单绑定时是一行路径，没有绑定时只显示「工作台」。
// 从 WorkbenchView.vue 拆出来：那一页已经贴着 400 行门禁。
defineProps({
  bindings: { type: Array, default: () => [] },
  projectId: { type: Number, default: null },
})

const emit = defineEmits(['change'])
</script>

<template>
  <div class="vsc-sidebar-header">
    <select
      v-if="bindings.length > 1"
      class="vsc-sidebar-project"
      :value="projectId === null ? '' : projectId"
      @change="emit('change', Number($event.target.value))"
    >
      <option v-for="binding in bindings" :key="binding.projectId" :value="binding.projectId">
        {{ binding.projectId }} · {{ binding.localPath }}
      </option>
    </select>
    <span
      v-else-if="bindings.length === 1"
      class="vsc-sidebar-path mono"
      :title="bindings[0].localPath"
    >
      {{ bindings[0].localPath }}
    </span>
    <span v-else>工作台</span>
  </div>
</template>
