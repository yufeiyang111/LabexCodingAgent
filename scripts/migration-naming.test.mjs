import test from 'node:test'
import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import {
  LEGACY_MIGRATION_EXCEPTIONS,
  checkMigrationsDirectory,
  classifyMigrationFilename,
  validateMigrationFilenames
} from './migration-naming.mjs'

const repoRoot = resolve(dirname(fileURLToPath(import.meta.url)), '..')

function withTempMigrationDir(filenames, fn) {
  const dir = mkdtempSync(join(tmpdir(), 'labex-migration-naming-'))
  try {
    for (const name of filenames) {
      writeFileSync(join(dir, name), '-- test fixture\n', 'utf8')
    }
    return fn(dir)
  } finally {
    rmSync(dir, { recursive: true, force: true })
  }
}

test('标准迁移命名 upgrade-YYYYMMDD.sql 通过', () => {
  for (const name of [
    'upgrade-20260908.sql',
    'upgrade-20261029.sql',
    'upgrade-20261128.sql',
    'upgrade-20240229.sql',
    'upgrade-20000229.sql'
  ]) {
    assert.deepEqual(classifyMigrationFilename(name), {
      valid: true,
      kind: 'standard'
    })
  }

  const result = validateMigrationFilenames([
    'upgrade-20260908.sql',
    'upgrade-20261029.sql',
    'upgrade-20261128.sql'
  ])
  assert.equal(result.ok, true)
  assert.deepEqual(result.invalid, [])
  assert.deepEqual(result.legacyExceptions, [])
  assert.match(result.detail, /3 个迁移脚本/)
})

test('精确历史兼容例外 upgrade-20261201-desktop-sync.sql 通过并显式标注唯一性', () => {
  assert.deepEqual(LEGACY_MIGRATION_EXCEPTIONS, ['upgrade-20261201-desktop-sync.sql'])
  assert.deepEqual(
    classifyMigrationFilename('upgrade-20261201-desktop-sync.sql'),
    { valid: true, kind: 'legacy-exception' }
  )

  const result = validateMigrationFilenames([
    'upgrade-20260908.sql',
    'upgrade-20261029.sql',
    'upgrade-20261128.sql',
    'upgrade-20261201-desktop-sync.sql'
  ])
  assert.equal(result.ok, true)
  assert.deepEqual(result.legacyExceptions, ['upgrade-20261201-desktop-sync.sql'])
  assert.match(result.detail, /唯一历史兼容例外/)
  assert.match(result.detail, /upgrade-YYYYMMDD\.sql/)
})

test('其他带后缀迁移名与错误日期格式一律失败', () => {
  const invalidNames = [
    'upgrade-20261128-sync-auto-tier.sql',
    'upgrade-20261301.sql',
    'upgrade-20261131.sql',
    'upgrade-20230229.sql',
    'upgrade-20261201-desktop-sync-v2.sql',
    'upgrade-20261202-desktop-sync.sql',
    'upgrade-20261201-extra.sql',
    'prefix-upgrade-20261201-desktop-sync.sql',
    'subdir/upgrade-20261201-desktop-sync.sql',
    'upgrade-2026121.sql',
    'upgrade-202612010.sql',
    'upgrade-2026-12-01.sql',
    'upgrade-202612ab.sql',
    'upgrade-YYYYMMDD.sql',
    '20261201.sql',
    'migrate-20261201.sql',
    'upgrade-20261201.SQL'
  ]

  for (const name of invalidNames) {
    assert.deepEqual(
      classifyMigrationFilename(name),
      { valid: false, kind: 'invalid' },
      `期望拒绝非法文件名: ${name}`
    )
  }

  const batch = validateMigrationFilenames([
    'upgrade-20260908.sql',
    'upgrade-20261201-desktop-sync.sql',
    'upgrade-20261128-sync-auto-tier.sql',
    'upgrade-2026-12-01.sql'
  ])
  assert.equal(batch.ok, false)
  assert.deepEqual(batch.invalid, [
    'upgrade-2026-12-01.sql',
    'upgrade-20261128-sync-auto-tier.sql'
  ])
  assert.match(batch.detail, /upgrade-20261128-sync-auto-tier\.sql/)
  assert.match(batch.detail, /upgrade-YYYYMMDD\.sql/)
})

test('目录测试夹具：合法目录通过，混入非法迁移名时阻断', () => {
  const passing = withTempMigrationDir(
    [
      'upgrade-20260908.sql',
      'upgrade-20261201-desktop-sync.sql',
      'README.txt'
    ],
    dir => checkMigrationsDirectory(dir)
  )
  assert.equal(passing.ok, true)
  assert.deepEqual(passing.files, [
    'upgrade-20260908.sql',
    'upgrade-20261201-desktop-sync.sql'
  ])
  assert.match(passing.detail, /唯一历史兼容例外/)

  const failing = withTempMigrationDir(
    [
      'upgrade-20260908.sql',
      'upgrade-20261201-desktop-sync.sql',
      'upgrade-20261128-sync-auto-tier.sql'
    ],
    dir => checkMigrationsDirectory(dir)
  )
  assert.equal(failing.ok, false)
  assert.deepEqual(failing.invalid, ['upgrade-20261128-sync-auto-tier.sql'])

  const missing = checkMigrationsDirectory(join(tmpdir(), 'non-existent-migrations-dir-xyz'))
  assert.equal(missing.ok, false)
  assert.match(missing.detail, /未找到/)
})

test('目录测试夹具：大写 .SQL 扩展名不得被静默跳过，必须交由命名规则拒绝', () => {
  const uppercase = withTempMigrationDir(
    ['upgrade-20260908.sql', 'upgrade-20261202.SQL'],
    dir => checkMigrationsDirectory(dir)
  )
  assert.equal(uppercase.ok, false)
  assert.deepEqual(uppercase.invalid, ['upgrade-20261202.SQL'])
  assert.match(uppercase.detail, /upgrade-20261202\.SQL/)
  assert.match(uppercase.detail, /upgrade-YYYYMMDD\.sql/)

  // 历史例外只认精确小写文件名，大写变体不属于例外范围
  const uppercaseException = withTempMigrationDir(
    ['upgrade-20260908.sql', 'upgrade-20261201-desktop-sync.SQL'],
    dir => checkMigrationsDirectory(dir)
  )
  assert.equal(uppercaseException.ok, false)
  assert.deepEqual(uppercaseException.invalid, ['upgrade-20261201-desktop-sync.SQL'])
  assert.deepEqual(uppercaseException.legacyExceptions, [])

  // 合法小写 .sql 与既有历史例外组合仍须通过
  const stillPassing = withTempMigrationDir(
    ['upgrade-20260908.sql', 'upgrade-20261201-desktop-sync.sql'],
    dir => checkMigrationsDirectory(dir)
  )
  assert.equal(stillPassing.ok, true)
  assert.deepEqual(stillPassing.files, [
    'upgrade-20260908.sql',
    'upgrade-20261201-desktop-sync.sql'
  ])
  assert.deepEqual(stillPassing.legacyExceptions, ['upgrade-20261201-desktop-sync.sql'])
})

test('preflight-release.mjs --only=migrations 在真实仓库通过并输出检测到的迁移与唯一例外说明', () => {
  const res = spawnSync(
    process.execPath,
    ['scripts/preflight-release.mjs', '--only=migrations'],
    { cwd: repoRoot, encoding: 'utf8' }
  )
  assert.equal(res.status, 0, res.stderr || res.stdout)
  assert.match(res.stdout, /upgrade-20260908\.sql/)
  assert.match(res.stdout, /upgrade-20261029\.sql/)
  assert.match(res.stdout, /upgrade-20261128\.sql/)
  assert.match(res.stdout, /upgrade-20261201-desktop-sync\.sql/)
  assert.match(res.stdout, /唯一历史兼容例外/)
  assert.match(res.stdout, /upgrade-YYYYMMDD\.sql/)
})
