<script setup>
// 工作区搜索侧栏面板：关键词、区分大小写、文件过滤、按文件分组结果。
//
// 状态策略与请求集中在 useWorkspaceSearch.js；点击命中项只向上抛出，由工作台走 openFile({ pendingPosition })。
import { onBeforeUnmount, ref, watch } from 'vue'
import FileIcon from './icons/FileIcon.vue'
import { useWorkspaceSearch } from '../composables/useWorkspaceSearch.js'

const props = defineProps({
  projectId: { type: Number, default: null },
})

const emit = defineEmits(['pick'])

const queryInput = ref(null)
const { state, grouped, runSearch, reset, cancelPending, setQuery, setInclude, toggleCaseSensitive } =
  useWorkspaceSearch({ getProjectId: () => props.projectId })

watch(
  () => props.projectId,
  () => reset(),
)

onBeforeUnmount(() => cancelPending())

const focusInput = () => {
  if (queryInput.value) {
    queryInput.value.focus()
    queryInput.value.select()
  }
}

const onKeydown = (event) => {
  if (event.key === 'Enter') {
    event.preventDefault()
    runSearch()
  }
}

defineExpose({ focusInput })
</script>

<template>
  <div class="wb-search">
    <div class="wb-search-form">
      <div class="wb-search-row">
        <input
          ref="queryInput"
          class="wb-search-input"
          type="text"
          autocomplete="off"
          placeholder="搜索文件内容"
          aria-label="搜索文件内容"
          :value="state.query"
          @input="setQuery($event.target.value)"
          @keydown="onKeydown"
        />
        <button
          type="button"
          class="wb-search-flag mono"
          :class="{ 'is-active': state.caseSensitive }"
          title="区分大小写"
          aria-label="区分大小写"
          :aria-pressed="state.caseSensitive ? 'true' : 'false'"
          @click="toggleCaseSensitive"
        >
          Aa
        </button>
      </div>
      <input
        class="wb-search-input wb-search-include"
        type="text"
        autocomplete="off"
        placeholder="包含文件（如 *.go, *.vue）"
        aria-label="包含文件"
        :value="state.include"
        @input="setInclude($event.target.value)"
        @keydown="onKeydown"
      />
    </div>

    <div v-if="state.error" class="wb-search-status is-error">{{ state.error }}</div>
    <div v-else-if="state.loading" class="wb-search-status">正在搜索…</div>
    <div v-else-if="state.truncated" class="wb-search-status is-warn">
      已达到上限，结果已截断（扫描 {{ state.scannedFiles }} 个文件，命中 {{ state.matches.length }} 处），请缩小范围
    </div>
    <div v-else-if="state.searched && grouped.length > 0" class="wb-search-status">
      在 {{ grouped.length }} 个文件中找到 {{ state.matches.length }} 处匹配（扫描 {{ state.scannedFiles }} 个文件）
    </div>

    <div class="wb-search-results">
      <div v-if="!state.loading && !state.error && state.query.trim() === ''" class="wb-search-empty">
        输入关键词在当前工作区中搜索
      </div>
      <div
        v-else-if="!state.loading && !state.error && state.searched && grouped.length === 0"
        class="wb-search-empty"
      >
        没有找到匹配结果
      </div>
      <div v-for="group in grouped" :key="group.path" class="wb-search-group">
        <div class="wb-search-file" :title="group.path">
          <FileIcon :path="group.path" />
          <span class="wb-search-filename">{{ group.fileName }}</span>
          <span v-if="group.dirPath" class="wb-search-dir">{{ group.dirPath }}</span>
          <span class="wb-search-count mono">{{ group.items.length }}</span>
        </div>
        <button
          v-for="hit in group.items"
          :key="`${hit.path}:${hit.line}`"
          type="button"
          class="wb-search-hit"
          :title="`${hit.path}:${hit.line}`"
          @click="emit('pick', hit)"
        >
          <span class="wb-search-line mono">{{ hit.line }}</span>
          <span class="wb-search-text">{{ hit.text }}</span>
        </button>
      </div>
    </div>
  </div>
</template>
