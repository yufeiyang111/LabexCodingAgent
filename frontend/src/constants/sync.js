// 唯一职责：同步相关的可调常量（冲突策略、状态文案、目录选择器选项）。
// 边界：只放常量与纯展示映射，不放同步逻辑（逻辑在 sync/ 域内）。

/** 与 changeSetSyncPlan.CONFLICT_POLICIES 保持同名，避免 UI 层出现第二套字符串。 */
export const SYNC_CONFLICT_POLICY_OPTIONS = Object.freeze([
  { value: 'strict', label: '严格：有冲突就停下', hint: '任一文件与云端基线不一致即整体不写入' },
  { value: 'skip', label: '跳过冲突文件', hint: '写入不冲突的部分，冲突项留给你手动处理' },
  { value: 'overwrite', label: '用云端覆盖本地', hint: '本地改动会被覆盖，仅在你确认放弃本地版本时使用' }
])

export const SYNC_DEFAULT_CONFLICT_POLICY = 'strict'

/**
 * daemon 模式下轮询 GET /sync/{ws}/status 的间隔。
 *
 * 500ms：daemon 的进度上限是 4 条/秒（FR-P-02），轮询再快也拿不到更多；
 * 再慢会让"12/73"一格一格跳得肉眼可见。每次响应只有几百字节（分片内容不随状态下发）。
 */
export const DAEMON_SYNC_POLL_INTERVAL_MS = 500

/** File System Access API 的选择器选项：只允许选目录，不创建新目录。 */
export const SYNC_DIRECTORY_PICKER_OPTIONS = Object.freeze({
  mode: 'readwrite',
  id: 'labex-sync-target',
  startIn: 'documents'
})

export const SYNC_STATE_LABELS = Object.freeze({
  idle: '待同步',
  scanning: '读取云端变更',
  planning: '比对本地文件',
  blocked: '存在冲突',
  applying: '写入本地',
  'rolling-back': '回退中',
  done: '已完成',
  failed: '失败'
})

export function syncStateLabel(state) {
  return SYNC_STATE_LABELS[state] ?? state ?? '未知状态'
}

/** 与 syncSessionState.SYNC_STATES 的取值逐一对齐；用于契约测试防止两处漂移。 */
export const SYNC_STATE_VALUES = Object.freeze(Object.keys(SYNC_STATE_LABELS))

/** 桌面端自动同步档位枚举（FR-T-04，由云端持久化）。 */
export const SYNC_TIERS = Object.freeze({
  MANUAL: 'L1',
  AUTO: 'L2'
})

/** 同步目标设备选择器的文案（FR-T-09 显式操作，禁止在组件模板内联）。 */
export const SYNC_TARGET_DEVICE_COPY = Object.freeze({
  label: '同步到',
  autoOption: '自动选择（推荐）',
  autoHint: '优先同步到最近同步过这个项目的设备',
  saving: '保存中…',
  saved: '已选择',
  clear: '恢复自动选择',
  empty: '还没有已确认的桌面端设备',
  offlineSuffix: '（离线，将在上线后同步）',
  errorPrefix: '切换目标设备失败：'
})

/** L1/L2 自动同步开关文案与提示（FR-T-04，禁止在组件模板内联）。 */
export const SYNC_AUTO_COPY = Object.freeze({
  title: '自动同步',
  tierL1Label: 'L1 手动',
  tierL2Label: 'L2 自动',
  enabledHint: 'L2 · Agent 改动完成后自动同步到本地',
  disabledHint: 'L1 · 仅在手动点击后同步',
  enabledNotice: '已开启自动同步（L2），Agent 改动完成后将自动下发',
  disabledNotice: '已关闭自动同步（L1），待发自动同步队列已取消',
  downgradedBadge: '已自动降级为手动',
  loadingLabel: '读取设置中…',
  updatingLabel: '切换中…',
  saveErrorPrefix: '设置保存失败：',
  toggleFailedFallback: '切换自动同步失败'
})
