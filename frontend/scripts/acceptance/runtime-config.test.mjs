import assert from 'node:assert/strict'
import test from 'node:test'
import { readFile } from 'node:fs/promises'

const agentRuntimeUrl = new URL('../../../scripts/acceptance/agent-runtime.ps1', import.meta.url)
const browserRuntimeUrl = new URL('../../../scripts/acceptance/browser-runtime.ps1', import.meta.url)
const agentRuntimeBytes = await readFile(agentRuntimeUrl)
const browserRuntimeBytes = await readFile(browserRuntimeUrl)
// CRLF 检出（Windows 上 core.autocrlf=true）不影响脚本行为，但会让按行拼接的断言失配。
const agentRuntime = agentRuntimeBytes.toString('utf8').replace(/\r\n/g, '\n')
const browserRuntime = browserRuntimeBytes.toString('utf8').replace(/\r\n/g, '\n')

test('agent acceptance script preserves the UTF-8 BOM required by Windows PowerShell 5', () => {
  assert.deepEqual([...agentRuntimeBytes.subarray(0, 3)], [0xef, 0xbb, 0xbf])
})

test('acceptance scripts contain no hidden ASCII control characters', () => {
  for (const [name, content] of [['agent-runtime.ps1', agentRuntime], ['browser-runtime.ps1', browserRuntime]]) {
    const forbidden = [...content].filter(character => {
      const codePoint = character.codePointAt(0)
      return codePoint < 0x20 && character !== '\t' && character !== '\r' && character !== '\n'
    })
    assert.deepEqual(forbidden, [], `${name} contains hidden control characters`)
  }
})

test('backend acceptance initializes its strict-mode cleanup flag before execution', () => {
  const initialization = agentRuntime.indexOf('$script:evidenceReported = $false')
  const firstTryBlock = agentRuntime.indexOf('try {')
  assert.notEqual(initialization, -1)
  assert.ok(firstTryBlock === -1 || initialization < firstTryBlock)
})

test('browser acceptance script preserves the UTF-8 BOM required by Windows PowerShell 5', () => {
  assert.deepEqual([...browserRuntimeBytes.subarray(0, 3)], [0xef, 0xbb, 0xbf])
})

test('browser acceptance bounds JVM native and heap memory', () => {
  assert.match(browserRuntime, /'-Xms64m'/)
  assert.match(browserRuntime, /'-Xmx512m'/)
  assert.match(browserRuntime, /'-XX:MaxMetaspaceSize=256m'/)
  assert.match(browserRuntime, /'-XX:ReservedCodeCacheSize=128m'/)
})

test('backend acceptance isolates local registration policy from workspace overrides', () => {
  assert.match(agentRuntime, /'--labex-agent\.auth\.invite-code-enabled=false'/)
})

test('backend acceptance readiness uses the public no-side-effect auth config endpoint', () => {
  assert.match(agentRuntime, /Invoke-WebRequest -UseBasicParsing -Uri \"\$baseUrl\/auth\/config\" -Method Get -TimeoutSec 3/)
  assert.doesNotMatch(agentRuntime, /Invoke-WebRequest -UseBasicParsing -Uri \"\$baseUrl\/auth\/login\" -Method Post/)
})

test('backend acceptance initializes isolated H2 scripts once and keeps the init bean without rerunning seeds', () => {
  const databaseStart = agentRuntime.indexOf('Start-AcceptanceDatabase\n    Initialize-AcceptanceDatabase\n    Start-AcceptanceBackend')
  assert.notEqual(databaseStart, -1)
  assert.match(agentRuntime, /org\.h2\.tools\.RunScript/)
  assert.match(agentRuntime, /'--spring\.sql\.init\.mode=always'/)
  assert.ok(agentRuntime.includes("$h2NoOpPath = Join-Path $databaseRoot 'no-op-h2.sql'"))
  assert.ok(agentRuntime.includes('--spring.sql.init.schema-locations=file:$($h2NoOpPath'))
  assert.ok(agentRuntime.includes('--spring.sql.init.data-locations=file:$($h2NoOpPath'))
})

test('backend acceptance starts and stops an isolated Redis for authentication', () => {
  assert.ok(agentRuntime.includes('function Start-AcceptanceRedis'))
  assert.ok(agentRuntime.includes('function Stop-AcceptanceRedis'))
  assert.ok(agentRuntime.includes('--spring.data.redis.url=redis://127.0.0.1:'))
  assert.ok(agentRuntime.includes('--labex-agent.auth.redis-url=redis://127.0.0.1:'))
  assert.ok(agentRuntime.includes('Start-AcceptanceRedis'))
  assert.ok(agentRuntime.includes('Stop-AcceptanceRedis'))
})

test('backend durable plan acceptance follows the native todo_write exposure contract', () => {
  assert.match(agentRuntime, /durablePlanExposure\.data\.definitions[\s\S]*?name -eq 'todo_write'/)
  assert.match(agentRuntime, /durablePlanExposure\.data\.definitions[\s\S]*?name -eq 'create_plan'/)
  assert.match(agentRuntime, /Durable plan scenario does not match the exposed todo_write tool contract/)
})

test('backend durable progress acceptance verifies the persisted write result after restart', () => {
  assert.match(agentRuntime, /tool_name = 'write_file'[\s\S]*?output_text LIKE '%durable-progress\.txt%'/)
  assert.match(agentRuntime, /durableExecutionProgressRestart/)
  assert.doesNotMatch(agentRuntime, /agent_runtime_projection|agent_run_progress version=/)
})

test('backend command approval acceptance follows the exposed shell tool contract', () => {
  assert.match(agentRuntime, /commandExposure = Get-RequiredEvent -Events \$commandEvents -Type 'TOOL_EXPOSURE'[\s\S]*?name -eq 'shell'[\s\S]*?name -eq 'list_files'[\s\S]*?does not match the exposed shell tool contract/)
  assert.match(agentRuntime, /Command approval scenario invoked list_files outside its durable tool exposure/)
})

test('backend compaction cancellation follows the exposed glob tool contract', () => {
  assert.match(agentRuntime, /compactionCancelExposure = Get-RequiredEvent -Events \$compactionCancelEvents -Type 'TOOL_EXPOSURE'[\s\S]*?name -eq 'glob'[\s\S]*?name -eq 'list_files'[\s\S]*?does not match the exposed glob tool contract/)
  assert.match(agentRuntime, /completedLargeGlob = Get-AcceptanceSqlScalar[\s\S]*?tool_name = 'glob'[\s\S]*?acceptance-compaction-large-tool-call/)
})

test('backend fork acceptance verifies history through durable task projection and compaction record', () => {
  assert.match(agentRuntime, /function Get-DurableConversationHistoryContent[\s\S]*?projectionVersion -ne 'durable-task-history-v1'/)
  assert.match(agentRuntime, /forkRestartHistory = Get-DurableConversationHistoryContent/)
  assert.match(agentRuntime, /compacted_head LIKE '%compaction-seed-1%'[\s\S]*?compacted_head LIKE '%fork-child-1%' AND retained_tail LIKE '%fork-child-2%'/)
  assert.doesNotMatch(agentRuntime, /Get-NextContextPreviewSectionContent/)
})

test('durable plan acceptance waits for its persisted question after workspace contention', () => {
  assert.match(agentRuntime, /function Wait-TaskEvent/)
  assert.match(agentRuntime, /Get-TaskEvents -TaskId \$TaskId/)
  assert.match(agentRuntime, /Wait-TaskEvent -TaskId \$durablePlanTaskId -Type 'USER_QUESTION'/)
})

test('question acceptance waits for its persisted question after workspace contention', () => {
  assert.match(agentRuntime, /questionTask = \$questionEvents \| Where-Object \{[\s\S]*?PSObject\.Properties\['data'\][\s\S]*?PSObject\.Properties\['taskId'\]/)
  assert.match(agentRuntime, /Wait-TaskEvent -TaskId \$questionTaskId -Type 'USER_QUESTION'/)
})
