import { existsSync, readdirSync } from 'node:fs'

export const STANDARD_MIGRATION_PATTERN = /^upgrade-\d{8}\.sql$/

/**
 * 唯一历史兼容例外：
 * `upgrade-20261201-desktop-sync.sql` 已随历史提交（a9cac58）合入仓库，
 * 且 `deploy/linux/apply-migrations.sh` 直接以文件 basename 作为
 * `t_schema_migration.migration_name` 台账主键。重命名会改变 ledger identity，
 * 因此仅对该精确文件名保留兼容例外；所有其他迁移仍必须严格匹配
 * `^upgrade-\d{8}\.sql$`。
 */
export const LEGACY_MIGRATION_EXCEPTIONS = Object.freeze([
  'upgrade-20261201-desktop-sync.sql'
])

const LEGACY_MIGRATION_EXCEPTION_SET = new Set(LEGACY_MIGRATION_EXCEPTIONS)

export function classifyMigrationFilename(filename) {
  if (typeof filename !== 'string') {
    return { valid: false, kind: 'invalid' }
  }
  if (STANDARD_MIGRATION_PATTERN.test(filename) && hasValidCalendarDate(filename)) {
    return { valid: true, kind: 'standard' }
  }
  if (LEGACY_MIGRATION_EXCEPTION_SET.has(filename)) {
    return { valid: true, kind: 'legacy-exception' }
  }
  return { valid: false, kind: 'invalid' }
}

function hasValidCalendarDate(filename) {
  const match = /^upgrade-(\d{4})(\d{2})(\d{2})\.sql$/.exec(filename)
  if (!match) return false

  const [, yearText, monthText, dayText] = match
  const year = Number(yearText)
  const month = Number(monthText)
  const day = Number(dayText)
  if (year === 0 || month < 1 || month > 12) return false

  const leapYear = year % 4 === 0 && (year % 100 !== 0 || year % 400 === 0)
  const daysInMonth = [31, leapYear ? 29 : 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31]
  return day >= 1 && day <= daysInMonth[month - 1]
}

export function validateMigrationFilenames(filenames) {
  const files = [...filenames].sort()
  const standard = []
  const legacyExceptions = []
  const invalid = []

  for (const file of files) {
    const { kind } = classifyMigrationFilename(file)
    if (kind === 'standard') {
      standard.push(file)
    } else if (kind === 'legacy-exception') {
      legacyExceptions.push(file)
    } else {
      invalid.push(file)
    }
  }

  if (invalid.length > 0) {
    return {
      ok: false,
      files,
      standard,
      legacyExceptions,
      invalid,
      detail:
        `命名不合规（新迁移必须匹配 upgrade-YYYYMMDD.sql；仅 ${LEGACY_MIGRATION_EXCEPTIONS.join(', ')} 为唯一历史兼容例外）: ${invalid.join(', ')}`
    }
  }

  const lines = [`${files.length} 个迁移脚本: ${files.join(', ') || '(空)'}`]
  if (legacyExceptions.length > 0) {
    lines.push(
      `唯一历史兼容例外: ${legacyExceptions.join(', ')}（保留既有台账标识；未来新迁移仍必须严格匹配 upgrade-YYYYMMDD.sql）`
    )
  }

  return {
    ok: true,
    files,
    standard,
    legacyExceptions,
    invalid,
    detail: lines.join('\n')
  }
}

export function checkMigrationsDirectory(dir) {
  if (!existsSync(dir)) {
    return {
      ok: false,
      files: [],
      standard: [],
      legacyExceptions: [],
      invalid: [],
      detail: '未找到 deploy/linux/migrations'
    }
  }
  // 扩展名筛选必须大小写不敏感：`upgrade-20261202.SQL` 之类的大小写变体若在这里被过滤掉，
  // 就永远不会进入下面的严格分类器，目录检查会静默通过。筛选只负责收窄候选集，
  // 是否合规一律由 classifyMigrationFilename 判定（它按精确小写 .sql 匹配）。
  const files = readdirSync(dir).filter(f => f.toLowerCase().endsWith('.sql'))
  return validateMigrationFilenames(files)
}
