<script setup>
// 看板：只读状态 + 三个受控动作（立即同步、退出后台、切换主题）。
//
// 判定逻辑全部来自 useDesktopState，视图只做渲染与派生——
// syncDisableReason / shutdownDisableReason 的判定顺序是契约。
import { computed, onMounted } from 'vue'
import DeviceCard from '../components/DeviceCard.vue'
import StatCard from '../components/StatCard.vue'
import StatsPanel from '../components/StatsPanel.vue'
import SyncPanel from '../components/SyncPanel.vue'
import {
  cancelShutdownConfirm,
  confirmShutdown,
  getActiveSyncs,
  isConfirmedUnpaired,
  openShutdownConfirm,
  refreshStats,
  refreshStatus,
  showsShutdownSection,
  shutdownDisableReason,
  syncDisableReason,
  triggerSync,
  uiState,
} from '../composables/useDesktopState.js'

const snap = computed(() => uiState.snapshot)
const showShutdown = computed(() => showsShutdownSection(snap.value))

const connState = computed(() => (snap.value && snap.value.connectionState) || 'connecting')
const connLabel = computed(() => (snap.value && snap.value.connectionLabel) || connState.value)

const platformBadge = computed(() => {
  const s = snap.value
  if (!s) return '-'
  return `${s.os || '-'}/${s.arch || '-'}${s.traySupported ? ' · 原生托盘' : ' · 仅本地UI'}`
})

const hasServerURL = computed(() => {
  const s = snap.value
  return Boolean(s && s.serverUrl && /^https?:\/\//i.test(s.serverUrl))
})

const webDevicesHref = computed(() => {
  const s = snap.value
  return hasServerURL.value ? `${s.serverUrl.replace(/\/+$/, '')}/devices` : '#'
})

const unpaired = computed(() => isConfirmedUnpaired(snap.value))

const pairingCommand = computed(() => {
  const s = snap.value
  const base = hasServerURL.value ? s.serverUrl.replace(/\/+$/, '') : '<URL>'
  return `labex-daemon pair --server ${base} --code <CODE>`
})

const alertText = computed(() => {
  if (uiState.shuttingDown) return '正在退出：后台服务正在完成在途写盘并安全释放锁。'
  if (uiState.statusUnreachable) return uiState.unreachableMessage || '无法读取本地状态接口。'
  const s = snap.value
  if (!s) return ''
  return s.credentialError || (connState.value !== 'connected' ? s.connectionDetail : '') || ''
})

const alertDanger = computed(() => {
  if (uiState.statusUnreachable) return true
  const c = connState.value
  return c === 'revoked' || c === 'protocol' || c === 'error'
})

const bindings = computed(() => {
  const s = snap.value
  return s && Array.isArray(s.bindings) ? s.bindings : []
})

const bindingRows = computed(() =>
  bindings.value.map((b) => ({
    title: `project ${b.projectId}`,
    detail: b.localPath || '-',
    tag: b.cursorError ? `游标异常: ${b.cursorError}` : `cursor ${b.cursor ?? 0}`,
  })),
)

const activeSyncs = computed(() => getActiveSyncs(snap.value))
const syncReason = computed(() => syncDisableReason(snap.value))
const shutdownReason = computed(() => shutdownDisableReason())

const lastSyncFiles = computed(() => {
  const s = snap.value
  const recs = s && Array.isArray(s.recentSyncs) ? s.recentSyncs : []
  if (recs.length === 0) return null
  return recs[0].appliedFiles ?? recs[0].files ?? 0
})

const pendingCount = computed(() => (snap.value && snap.value.pendingCount) || 0)

const statCards = computed(() => [
  {
    label: '已绑定目录',
    value: String(bindings.value.length),
    note: bindings.value.length === 0 ? '尚未绑定本地目录' : '可同步的工作区',
  },
  {
    label: '待处理变更',
    value: String(pendingCount.value),
    note: pendingCount.value > 0 ? '等待同步的变更' : '无待处理变更',
  },
  {
    label: '最近同步文件数',
    value: lastSyncFiles.value === null ? '—' : String(lastSyncFiles.value),
    note: lastSyncFiles.value === null ? '本次运行尚未收到同步记录' : '最近一次同步写盘数',
  },
  {
    label: '连接状态',
    value: connLabel.value,
    note: (snap.value && snap.value.serverUrl) || '未配对',
  },
])

onMounted(() => {
  refreshStats()
})
</script>

<template>
  <div class="container">
    <div v-if="alertText" class="alert" :class="{ 'is-danger': alertDanger }">
      {{ alertText }}
    </div>

    <section v-if="unpaired" class="pairing-guide">
      <strong>本机尚未配对</strong>
      <div class="action-note">
        请先前往网页设备管理页获取配对码，在终端执行以下命令完成配对后点击「刷新状态」：
      </div>
      <div class="pairing-command mono">{{ pairingCommand }}</div>
    </section>

    <section class="stat-grid">
      <StatCard
        v-for="card in statCards"
        :key="card.label"
        :label="card.label"
        :value="card.value"
        :note="card.note"
      />
    </section>

    <DeviceCard
      :snapshot="snap"
      :platform-badge="platformBadge"
      :refreshing="uiState.manualRefreshPending"
      :shutting-down="uiState.shuttingDown"
      :has-server-u-r-l="hasServerURL"
      :web-devices-href="webDevicesHref"
      @refresh="refreshStatus({ manual: true })"
    />

    <section class="card">
      <div class="card-head">
        <h2 class="card-title">已绑定本地目录与游标</h2>
        <span class="tag-pill">{{ bindings.length }} 条</span>
      </div>
      <ul class="list">
        <li v-if="bindingRows.length === 0" class="empty-note">
          尚未绑定本地目录；请通过 --bind 或 config.json 配置映射。
        </li>
        <li v-for="row in bindingRows" :key="row.title + row.detail" class="list-row">
          <div>
            <strong>{{ row.title }}</strong>
            <div class="mono">{{ row.detail }}</div>
          </div>
          <span class="tag-pill mono">{{ row.tag }}</span>
        </li>
      </ul>
    </section>

    <SyncPanel
      :snapshot="snap"
      :active-syncs="activeSyncs"
      :sync-reason="syncReason"
      :sync-feedback="uiState.syncFeedback"
      @sync="triggerSync"
    />

    <StatsPanel :stats="uiState.stats" :error="uiState.statsError" />

    <section v-if="showShutdown" class="card">
      <div class="card-head">
        <h2 class="card-title">后台服务控制</h2>
        <span class="tag-pill">Linux 桌面会话</span>
      </div>
      <div class="action-bar">
        <button
          type="button"
          class="btn is-danger"
          :disabled="Boolean(shutdownReason) || uiState.shutdownSubmitting"
          @click="openShutdownConfirm"
        >
          退出后台
        </button>
        <span class="action-note">
          {{ shutdownReason || '仅停止后台服务与同步；直接关闭窗口仍保持后台运行。' }}
        </span>
      </div>
      <div v-if="uiState.shutdownConfirmOpen && !uiState.shuttingDown" class="confirm-panel">
        <p class="confirm-text">
          确认停止后台服务？退出后将断开设备连接并停止后台自动与手动同步，正在写盘的同步会在安全收尾后退出。
        </p>
        <div class="action-bar">
          <button
            type="button"
            class="btn is-danger"
            :disabled="uiState.shutdownSubmitting || uiState.shuttingDown"
            @click="confirmShutdown"
          >
            确认退出后台
          </button>
          <button
            type="button"
            class="btn"
            :disabled="uiState.shutdownSubmitting || uiState.shuttingDown"
            @click="cancelShutdownConfirm"
          >
            取消
          </button>
        </div>
      </div>
      <div
        v-if="uiState.shutdownFeedback && uiState.shutdownFeedback.message"
        class="feedback"
        :class="{
          'is-danger': uiState.shutdownFeedback.kind === 'danger',
          'is-info': uiState.shutdownFeedback.kind === 'info',
        }"
      >
        {{ uiState.shutdownFeedback.message }}
      </div>
    </section>

    <p class="footer-note">
      本页仅通过 127.0.0.1 回环接口提供状态视图与受控动作；配对、确认、吊销与 L2 自动同步档位请前往网页端操作。
    </p>
  </div>
</template>
