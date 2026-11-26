// Todo 面板的纯投影：durable planJson / 数组 / 纯文本三种来源统一成 { text, status, isHeader, index }。
// 后端 TodoWriteTool 已把常见状态词归一为 status 字段，结构化数据只信 status；
// 文本规则只服务旧的字符串计划，以及旧解析器留下的 "completed] 标题" 残片。

const COMPLETED_WORDS = new Set(['x', '✓', '✔', '✅', '☑', 'done', 'completed', 'complete', 'finished', 'ok', 'yes', 'true'])
const CURRENT_WORDS = new Set(['~', '>', 'in progress', 'inprogress', 'current', 'next', 'doing', 'started', 'running', 'wip', 'active', '🔄', '⏳', '👉', '进行中', '当前'])

const LIST_ITEM = /^\s*(?:(?:[-*+]|\d+[.)])\s+)?\[(?<mark>[^\]]*)\]\s*(?<title>.*)$/
const EMOJI_PREFIX = /^(?<mark>✅|☑|✓|✔|🔄|⏳|👉|⬜|已完成|进行中|当前|待办)\s*[:：]?\s*(?<title>.*)$/
const BROKEN_FRAGMENT = /^(?<mark>completed|done|finished|in[ _-]?progress|pending|todo)\]\s*(?<title>.*)$/i

function normalizeMark(mark) {
  return String(mark ?? '').trim().toLowerCase().replace(/[[\]]/g, '').replace(/[_-]+/g, ' ').replace(/\s+/g, ' ').trim()
}

function statusFromMark(mark) {
  const key = normalizeMark(mark)
  if (COMPLETED_WORDS.has(key)) return 'completed'
  if (CURRENT_WORDS.has(key)) return 'current'
  return 'pending'
}

function statusFromItem(item = {}) {
  const key = normalizeMark(item.status)
  if (COMPLETED_WORDS.has(key) || item.completed === true) return 'completed'
  if (CURRENT_WORDS.has(key) || item.current === true) return 'current'
  if (key || item.completed === false) return 'pending'
  return null
}

function stripBullet(text) {
  return String(text ?? '').replace(/^\s*(?:[-*+]|\d+[.)])\s+/, '').trim()
}

/**
 * 把一行计划文本拆成 { text, status, isHeader, legacy }。
 * legacy=true 表示标题里还带着旧解析器留下的 "completed] …" 残片——此时它的状态比 durable 行里的
 * pending 更可信（旧解析器把 [completed] 误记成了未完成）。绝不剥掉标题开头的字母或数字。
 */
export function parsePlanLine(raw) {
  const line = String(raw ?? '').trim()
  const isHeader = line.startsWith('#')
  if (isHeader) return { text: line.replace(/^#+\s*/, '').trim(), status: 'pending', isHeader: true, legacy: false }

  const broken = BROKEN_FRAGMENT.exec(line)
  const source = broken ? broken.groups.title : line
  const textStatus = broken ? statusFromMark(broken.groups.mark) : 'pending'

  const bracket = LIST_ITEM.exec(source)
  if (bracket) {
    return { text: stripBullet(bracket.groups.title) || source, status: statusFromMark(bracket.groups.mark), isHeader: false, legacy: false }
  }
  const bare = stripBullet(source)
  const emoji = EMOJI_PREFIX.exec(bare)
  if (emoji) {
    return { text: stripBullet(emoji.groups.title) || bare, status: statusFromMark(emoji.groups.mark), isHeader: false, legacy: false }
  }
  return { text: bare || line, status: textStatus, isHeader: false, legacy: Boolean(broken) }
}

/** 结构化条目：status 字段优先，其次 completed/current 布尔，最后才看标题文本。 */
export function projectPlanItem(item, index) {
  const rawText = typeof item === 'string' ? item : (item?.title || item?.text || '')
  const parsed = parsePlanLine(rawText)
  const source = typeof item === 'object' && item !== null ? item : {}
  return {
    text: parsed.text,
    status: parsed.legacy ? parsed.status : (statusFromItem(source) ?? parsed.status),
    isHeader: parsed.isHeader,
    index: source.index || index
  }
}

function parseStructuredList(planJson) {
  if (typeof planJson !== 'string' || !planJson.trim()) return null
  try {
    const parsed = JSON.parse(planJson)
    return Array.isArray(parsed) && parsed.length > 0 ? parsed : null
  } catch {
    return null
  }
}

export function projectPlanItems(plan, planJson) {
  const structured = parseStructuredList(planJson) ?? (Array.isArray(plan) && plan.length > 0 ? plan : null)
  if (structured) return structured.map(projectPlanItem)
  const text = typeof plan === 'string' ? plan : ''
  return text.split('\n').map(line => line.trim()).filter(Boolean).map(projectPlanItem)
}
