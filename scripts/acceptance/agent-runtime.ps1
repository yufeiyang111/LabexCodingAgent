[CmdletBinding()]
param(
    [int]$BackendPort = 18080,
    [string]$JarPath = '',
    [int]$TimeoutSeconds = 90,
    [switch]$SkipNormalProfileCheck
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$script:evidenceReported = $false

$repoRoot = (Resolve-Path (Join-Path $PSScriptRoot '..\..')).Path
if ([string]::IsNullOrWhiteSpace($JarPath)) {
    $candidate = Get-ChildItem -LiteralPath (Join-Path $repoRoot 'backend\target') -Filter 'labex-agent-backend-*.jar' -File -ErrorAction SilentlyContinue |
        Where-Object { $_.Name -notmatch '\.original$' } |
        Sort-Object LastWriteTime -Descending |
        Select-Object -First 1
    if (-not $candidate) { throw '未找到后端 JAR，请先运行 backend\mvn -q -DskipTests package。' }
    $JarPath = $candidate.FullName
}
$JarPath = (Resolve-Path -LiteralPath $JarPath).Path
$baseUrl = "http://127.0.0.1:$BackendPort/api"
$runId = [Guid]::NewGuid().ToString('N')
$logRoot = Join-Path ([IO.Path]::GetTempPath()) "labex-agent-acceptance-$runId"
New-Item -ItemType Directory -Force -Path $logRoot | Out-Null
$workspaceRoot = Join-Path $repoRoot "workspaces\acceptance-$runId"
$databaseRoot = Join-Path $workspaceRoot '.acceptance-db'
$h2SchemaPath = Join-Path $databaseRoot 'schema-h2.sql'
$h2DataPath = Join-Path $databaseRoot 'data-h2.sql'
$h2NoOpPath = Join-Path $databaseRoot 'no-op-h2.sql'
$h2JarPath = Join-Path $databaseRoot 'h2.jar'
$h2ServerProcess = $null
$script:acceptanceRedisStarted = $false
$redisPortProbe = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, 0)
$redisPortProbe.Start()
$acceptanceRedisPort = ([Net.IPEndPoint]$redisPortProbe.LocalEndpoint).Port
$redisPortProbe.Stop()
$acceptanceRedisPidPath = "/tmp/labex-agent-acceptance-$runId.pid"
$acceptanceRedisLogPath = "/tmp/labex-agent-acceptance-$runId.log"
$h2PortProbe = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, 0)
$h2PortProbe.Start()
$h2ServerPort = ([Net.IPEndPoint]$h2PortProbe.LocalEndpoint).Port
$h2PortProbe.Stop()
$h2JdbcUrl = "jdbc:h2:tcp://127.0.0.1:$h2ServerPort/$($databaseRoot.Replace('\', '/'))/labex-agent;MODE=MySQL;DATABASE_TO_LOWER=TRUE;DEFAULT_NULL_ORDERING=HIGH;DB_CLOSE_ON_EXIT=FALSE"
New-Item -ItemType Directory -Force -Path $databaseRoot | Out-Null
Add-Type -AssemblyName System.IO.Compression.FileSystem
$backendArchive = [IO.Compression.ZipFile]::OpenRead($JarPath)
try {
    $h2Entry = $backendArchive.Entries | Where-Object { $_.FullName -like 'BOOT-INF/lib/h2-*.jar' } | Select-Object -First 1
    if (-not $h2Entry) { throw 'Packaged backend does not contain the H2 runtime.' }
    [IO.Compression.ZipFileExtensions]::ExtractToFile($h2Entry, $h2JarPath, $true)
} finally {
    $backendArchive.Dispose()
}
$schemaSource = Join-Path $repoRoot 'backend\src\main\resources\sql\schema.sql'
$schemaText = [IO.File]::ReadAllText($schemaSource, [Text.Encoding]::UTF8)
$mysqlPrefixIndex = 'pattern(191)'
if (-not $schemaText.Contains($mysqlPrefixIndex)) {
    throw 'MySQL schema compatibility marker pattern(191) was not found.'
}
[IO.File]::WriteAllText($h2SchemaPath, $schemaText.Replace($mysqlPrefixIndex, 'pattern'), [Text.UTF8Encoding]::new($false))
$dataSource = Join-Path $repoRoot 'backend\src\main\resources\sql\data.sql'
$dataText = [IO.File]::ReadAllText($dataSource, [Text.Encoding]::UTF8)
$mysqlUpsertPattern = '(?s)(INSERT INTO t_tutorial_document \([^\r\n]+\)\s*VALUES\s*\(.*?\))\s*ON DUPLICATE KEY UPDATE\s*.*?;'
$h2DataText = [regex]::Replace($dataText, $mysqlUpsertPattern, { param($match) $match.Groups[1].Value + ';' })
$h2DataText = $h2DataText -replace '(?i)\bIF\s*\(', 'CASE WHEN '
if ($h2DataText -match '(?i)ON DUPLICATE KEY') { throw 'H2 acceptance data translation left MySQL upsert syntax behind.' }
[IO.File]::WriteAllText($h2DataPath, $h2DataText, [Text.UTF8Encoding]::new($false))
[IO.File]::WriteAllText($h2NoOpPath, 'SELECT 1;' + [Environment]::NewLine, [Text.UTF8Encoding]::new($false))
$backendProcess = $null
$token = $null
$projectId = $null
$configId = $null
$compactionConfigId = $null
$smallConfigId = $null
$unconfiguredConfigId = $null
$evidence = [ordered]@{
    runId = $runId
    backendPort = $BackendPort
    questionRestart = $false
    permissionRestart = $false
    commandApproveRestart = $false
    commandRejectRestart = $false
    approvedCommandCancellation = $false
    approvedCommandCancellationElapsedMs = $null
    approvedCommandRestartRecovery = $false
    approvedCommandRestartProcessId = $null
    checkoutContention = $false
    runMessagePartProjection = $false
    toolPartAuthority = $false
    manualCompaction = $false
    manualCompactionAuthority = $false
    manualCompactionSourceMaxTaskId = $null
    manualCompactionExecutionEpoch = $null
    compactionEpochRecovery = $false
    compactionCancellationTerminal = $false
    compactionCancellationElapsedMs = $null
    staticContextBlocked = $false
    contextWindowUnconfigured = $false
    completionEvidence = $false
    workspacePostconditionCompletion = $false
    normalProfileProviderIsolation = $false
    lifecycleTransitionAudit = $false
    singleAuthoritativeTerminalEvent = $false
    authoritativeFailureProjection = $false
    authoritativeCancellationProjection = $false
    authoritativeModelRetryProjection = $false
    outboxTranscriptRepair = $false
    outboxSequenceFence = $false
    strictTextToolFallback = $false
    nativeToolInputGate = $false
    isolatedDatabase = $false
    durableForkBoundary = $false
    durableForkRestart = $false
    durableForkCompaction = $false
    durableForkParentTaskId = $null
    durableForkChildSourceMaxTaskId = $null
    legacyHistoryMigration = $false
    legacyHistoryMigrationRestart = $false
    legacyHistoryMigrationTaskId = $null
    legacyHistoryReaderHitOnce = $false
    legacyCheckpointInspectionRestart = $false
    legacyCheckpointInspectionTaskId = $null
    legacyMigrationUserForbidden = $false
    legacyMigrationAdminReport = $false
    durablePlanRestart = $false
    durablePlanCheckpointIndependent = $false
    durablePlanTaskId = $null
    durablePlanRevision = $null
    durableExecutionProgressRestart = $false
    durableExecutionProgressCheckpointRetired = $false
    durableExecutionProgressEventOrder = $false
    durableExecutionProgressTaskId = $null
    cleanup = $false
}

function Test-PortFree {
    param([int]$Port)
    $listener = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, $Port)
    try {
        $listener.Start()
        return $true
    } catch [Net.Sockets.SocketException] {
        return $false
    } finally {
        try { $listener.Stop() } catch { }
    }
}

function Assert-PortFree {
    param([int]$Port)
    if (-not (Test-PortFree -Port $Port)) {
        throw "验收端口 $Port 已被其他进程占用，脚本拒绝接管。"
    }
}

function Start-AcceptanceDatabase {
    Assert-PortFree -Port $h2ServerPort
    $stdout = Join-Path $logRoot 'h2-server-out.log'
    $stderr = Join-Path $logRoot 'h2-server-err.log'
    $arguments = @(
        '-Xms64m', '-Xmx256m', '-XX:MaxMetaspaceSize=96m', '-XX:ReservedCodeCacheSize=32m',
        '-cp', $h2JarPath, 'org.h2.tools.Server', '-tcp', '-tcpPort', [string]$h2ServerPort,
        '-baseDir', $databaseRoot, '-ifNotExists'
    )
    $script:h2ServerProcess = Start-Process -FilePath 'java' -ArgumentList $arguments -PassThru -WindowStyle Hidden -RedirectStandardOutput $stdout -RedirectStandardError $stderr
    $deadline = [DateTime]::UtcNow.AddSeconds(20)
    while ([DateTime]::UtcNow -lt $deadline) {
        if ($script:h2ServerProcess.HasExited) {
            throw "Isolated H2 server exited early, exitCode=$($script:h2ServerProcess.ExitCode), logs=$logRoot"
        }
        if (-not (Test-PortFree -Port $h2ServerPort)) { return }
        Start-Sleep -Milliseconds 150
    }
    throw "Isolated H2 server did not listen on port $h2ServerPort within 20 seconds."
}

function Initialize-AcceptanceDatabase {
    foreach ($scriptPath in @($h2SchemaPath, $h2DataPath)) {
        $previousErrorAction = $ErrorActionPreference
        try {
            $ErrorActionPreference = 'Continue'
            $output = @(& java -cp $h2JarPath org.h2.tools.RunScript -url $h2JdbcUrl -user sa -script $scriptPath 2>&1)
            $exitCode = $LASTEXITCODE
        } finally {
            $ErrorActionPreference = $previousErrorAction
        }
        if ($exitCode -ne 0) {
            throw "Isolated H2 initialization failed for $scriptPath with exitCode=$exitCode`n$($output -join "`n")"
        }
    }
}

function Invoke-AcceptanceSql {
    param([Parameter(Mandatory)][string]$Sql)
    $previousErrorAction = $ErrorActionPreference
    try {
        # Windows PowerShell 5 会把 Java 的普通 stderr 提示包装成 ErrorRecord；真实成败只看进程退出码。
        # H2 Shell 对 SQL 错误仍返回 exit 0，只打印 "Error:" 行；必须扫描输出，否则失败的 DELETE/INSERT 会被静默吞掉。
        $ErrorActionPreference = 'Continue'
        $attempt = 0
        $maxAttempts = 6
        while ($true) {
            $attempt++
            $output = @(& java -cp $h2JarPath org.h2.tools.Shell -url $h2JdbcUrl -user sa -sql $Sql 2>&1)
            $exitCode = $LASTEXITCODE
            $errorLines = @($output | Where-Object { $_ -match '^\s*Error:' })
            if ($exitCode -eq 0 -and $errorLines.Count -eq 0) { break }
            $errorText = ($errorLines -join "`n")
            $lockRetryable = $errorText -match 'Timeout trying to lock|LockTimeoutException|deadlock|TimeoutException|Concurrent update|concurrent update'
            if ($lockRetryable -and $attempt -lt $maxAttempts) {
                Start-Sleep -Milliseconds 800
                continue
            }
            break
        }
    } finally {
        $ErrorActionPreference = $previousErrorAction
    }
    if ($exitCode -ne 0 -or $errorLines.Count -gt 0) {
        throw "Acceptance SQL failed with exitCode=$exitCode`n$($output -join "`n")"
    }
    return $output
}

function Get-AcceptanceSqlScalar {
    param([Parameter(Mandatory)][string]$Sql)
    $values = @(Invoke-AcceptanceSql -Sql $Sql |
        ForEach-Object { ([string]$_).Trim() } |
        Where-Object { $_ -match '^-?\d+$' })
    if ($values.Count -eq 0) {
        throw "Acceptance SQL returned no integer scalar for query: $Sql"
    }
    return [long]$values[0]
}

function Stop-AcceptanceDatabase {
    $server = $script:h2ServerProcess
    $script:h2ServerProcess = $null
    if (-not $server) { return }
    $server.Refresh()
    if (-not $server.HasExited) {
        Stop-Process -Id $server.Id -Force
        $server.WaitForExit(10000) | Out-Null
    }
}

function Start-AcceptanceRedis {
    Assert-PortFree -Port $acceptanceRedisPort
    & wsl.exe -d Debian -e sh -lc "redis-server --bind 127.0.0.1 --port $acceptanceRedisPort --save '' --appendonly no --daemonize yes --pidfile $acceptanceRedisPidPath --logfile $acceptanceRedisLogPath"
    if ($LASTEXITCODE -ne 0) {
        throw '无法启动本次 acceptance 专用 Redis（WSL Debian）。'
    }
    $script:acceptanceRedisStarted = $true
    $deadline = [DateTime]::UtcNow.AddSeconds(20)
    while ([DateTime]::UtcNow -lt $deadline) {
        & wsl.exe -d Debian -e sh -lc "redis-cli -h 127.0.0.1 -p $acceptanceRedisPort ping 2>/dev/null" | Out-Null
        if ($LASTEXITCODE -eq 0) {
            return
        }
        Start-Sleep -Milliseconds 200
    }
    throw "本次 acceptance 专用 Redis 未在 20 秒内就绪：$acceptanceRedisPort"
}

function Stop-AcceptanceRedis {
    if (-not $script:acceptanceRedisStarted) { return }
    & wsl.exe -d Debian -e sh -lc "redis-cli -h 127.0.0.1 -p $acceptanceRedisPort shutdown nosave >/dev/null 2>&1 || true" | Out-Null
    $script:acceptanceRedisStarted = $false
}

function Remove-OwnedWorkspace {
    $workspaceBase = [IO.Path]::GetFullPath((Join-Path $repoRoot 'workspaces'))
    $resolved = [IO.Path]::GetFullPath($workspaceRoot)
    if ([IO.Path]::GetDirectoryName($resolved) -ne $workspaceBase -or
        -not [IO.Path]::GetFileName($resolved).StartsWith('acceptance-', [StringComparison]::OrdinalIgnoreCase)) {
        throw "Refusing to clean a non-acceptance workspace: $resolved"
    }
    if ([IO.Directory]::Exists($resolved)) {
        [IO.Directory]::Delete($resolved, $true)
    }
}

function Start-AcceptanceBackend {
    param([string]$Profile)
    Assert-PortFree -Port $BackendPort
    $stdout = Join-Path $logRoot "$Profile-out.log"
    $stderr = Join-Path $logRoot "$Profile-err.log"
    $arguments = @(
        '-Xms64m', '-Xmx512m', '-XX:MaxMetaspaceSize=256m', '-XX:ReservedCodeCacheSize=128m',
        '-Dfile.encoding=UTF-8',
        '-Dlabex.acceptance.hold.ms=12000',
        '-Dlabex.acceptance.compaction.hold.ms=12000',
        '-jar', $JarPath,
        "--server.port=$BackendPort",
        "--spring.profiles.active=$Profile",
        "--labex-agent.project-base-path=$workspaceRoot",
        "--labex-agent.instance-id=acceptance-$runId-$Profile",
        "--labex-agent.process-host-id=acceptance-host-$runId",
        '--labex-agent.auth.invite-code-enabled=false',
        "--spring.data.redis.url=redis://127.0.0.1:$acceptanceRedisPort",
        "--labex-agent.auth.redis-url=redis://127.0.0.1:$acceptanceRedisPort",
        '--spring.sql.init.mode=always',
        "--spring.sql.init.schema-locations=file:$($h2NoOpPath.Replace('\', '/'))",
        "--spring.sql.init.data-locations=file:$($h2NoOpPath.Replace('\', '/'))",
        '--labex-agent.execution-lease-duration-ms=15000',
        '--labex-agent.execution-heartbeat-interval-ms=1000',
        '--spring.datasource.driver-class-name=org.h2.Driver',
        "--spring.datasource.url=$h2JdbcUrl",
        '--spring.datasource.username=sa',
        '--spring.datasource.password='
    )
    $script:backendProcess = Start-Process -FilePath 'java' -ArgumentList $arguments -PassThru -WindowStyle Hidden -RedirectStandardOutput $stdout -RedirectStandardError $stderr
    $deadline = [DateTime]::UtcNow.AddSeconds($TimeoutSeconds)
    while ([DateTime]::UtcNow -lt $deadline) {
        if ($script:backendProcess.HasExited) {
            throw "后端进程提前退出，exitCode=$($script:backendProcess.ExitCode)，日志目录：$logRoot"
        }
        try {
            $response = Invoke-WebRequest -UseBasicParsing -Uri "$baseUrl/auth/config" -Method Get -TimeoutSec 3
            if ($response.StatusCode -ge 200 -and $response.StatusCode -lt 500) { return }
        } catch {
            Start-Sleep -Milliseconds 350
        }
    }
    throw "后端在 $TimeoutSeconds 秒内未就绪，日志目录：$logRoot"
}

function Test-ProcessAlive {
    param([Parameter(Mandatory)][long]$ProcessId)
    return $null -ne (Get-Process -Id $ProcessId -ErrorAction SilentlyContinue)
}

function Stop-AcceptanceBackend {
    if ($script:backendProcess -and -not $script:backendProcess.HasExited) {
        Stop-Process -Id $script:backendProcess.Id -Force
        $script:backendProcess.WaitForExit(10000) | Out-Null
    }
    $script:backendProcess = $null
    $deadline = [DateTime]::UtcNow.AddSeconds(10)
    while ([DateTime]::UtcNow -lt $deadline) {
        if (Test-PortFree -Port $BackendPort) { return }
        Start-Sleep -Milliseconds 200
    }
    throw "停止自有后端后端口 $BackendPort 仍未释放。"
}

function Get-Headers {
    if ([string]::IsNullOrWhiteSpace($script:token)) { return @{} }
    return @{ Authorization = "Bearer $($script:token)" }
}

function Invoke-ApiData {
    param(
        [Parameter(Mandatory)][string]$Path,
        [ValidateSet('GET','POST','PUT','DELETE')][string]$Method = 'GET',
        [object]$Body = $null,
        [switch]$Anonymous
    )
    $parameters = @{
        Uri = "$baseUrl$Path"
        Method = $Method
        TimeoutSec = 30
    }
    if (-not $Anonymous) { $parameters.Headers = Get-Headers }
    if ($null -ne $Body) {
        $parameters.ContentType = 'application/json'
        $parameters.Body = ($Body | ConvertTo-Json -Depth 20 -Compress)
    }
    $response = Invoke-RestMethod @parameters
    if ($null -eq $response -or $response.code -ne 0) {
        $message = if ($response) { $response.message } else { 'empty response' }
        throw "API $Method $Path 失败：$message"
    }
    return $response.data
}

function Get-ApiStatusCode {
    param(
        [Parameter(Mandatory)][string]$Path,
        [ValidateSet('GET','POST','PUT','DELETE')][string]$Method = 'GET'
    )
    try {
        $response = Invoke-WebRequest -UseBasicParsing -Uri "$baseUrl$Path" -Method $Method -Headers (Get-Headers) -TimeoutSec 30
        return [int]$response.StatusCode
    } catch {
        $response = $_.Exception.Response
        if ($null -eq $response -or $null -eq $response.StatusCode) {
            throw
        }
        return [int]$response.StatusCode
    }
}

function ConvertTo-LegacyCheckpointSegment {
    param([Parameter(Mandatory)][string]$Value)
    $normalized = [regex]::Replace($Value, '[^a-zA-Z0-9._-]', '_')
    if ($normalized -ceq $Value) {
        return $normalized
    }
    $sha256 = [Security.Cryptography.SHA256]::Create()
    try {
        $digest = $sha256.ComputeHash([Text.Encoding]::UTF8.GetBytes($Value))
        $suffix = -join ($digest[0..5] | ForEach-Object { $_.ToString('x2') })
        return "$normalized-$suffix"
    } finally {
        $sha256.Dispose()
    }
}

function ConvertFrom-AgentSse {
    param([string]$Text)
    $normalized = $(if ($null -eq $Text) { '' } else { $Text }) -replace "`r`n", "`n" -replace "`r", "`n"
    $events = [Collections.Generic.List[object]]::new()
    foreach ($frame in [regex]::Split($normalized, "`n`n+")) {
        if ([string]::IsNullOrWhiteSpace($frame)) { continue }
        $eventId = $null
        $eventName = $null
        $dataLines = [Collections.Generic.List[string]]::new()
        foreach ($line in ($frame -split "`n")) {
            if ($line.StartsWith(':')) { continue }
            if ($line.StartsWith('id:')) { $eventId = $line.Substring(3).Trim(); continue }
            if ($line.StartsWith('event:')) { $eventName = $line.Substring(6).Trim(); continue }
            if ($line.StartsWith('data:')) { $dataLines.Add($line.Substring(5).TrimStart()) }
        }
        if ($dataLines.Count -eq 0) { continue }
        try {
            $event = (($dataLines -join "`n") | ConvertFrom-Json)
            if ($eventId) { Add-Member -InputObject $event -NotePropertyName eventId -NotePropertyValue $eventId -Force }
            if ($eventName) { Add-Member -InputObject $event -NotePropertyName sseEvent -NotePropertyValue $eventName -Force }
            $events.Add($event)
        } catch {
            throw "SSE JSON 解析失败（eventId=$eventId）：$($_.Exception.Message)"
        }
    }
    return @($events)
}

function Invoke-AgentStream {
    param([string]$Message, [string]$ConversationId = '', [switch]$BackgroundRun)
    $payload = [ordered]@{
        sessionId = [Guid]::NewGuid().ToString()
        conversationId = $ConversationId
        mode = 'build'
        message = $Message
        activePath = ''
        modelConfigId = $script:configId
        backgroundRun = [bool]$BackgroundRun
    }
    $response = Invoke-WebRequest -UseBasicParsing -Uri "$baseUrl/student/projects/$projectId/agent/stream" -Method Post -Headers (Get-Headers) -ContentType 'application/json' -Body ($payload | ConvertTo-Json -Compress) -TimeoutSec $TimeoutSeconds
    return ConvertFrom-AgentSse -Text $response.Content
}

function Get-DurableConversationHistoryContent {
    param([Parameter(Mandatory)][string]$ConversationId)
    $history = Invoke-ApiData -Path "/student/projects/$projectId/agent/conversations/$ConversationId/messages?limit=50"
    if ([string]$history.projectionVersion -ne 'durable-task-history-v1') {
        throw "Conversation $ConversationId did not expose durable task history."
    }
    $turnContent = @($history.turns | ForEach-Object {
        @([string]$_.userContent, [string]$_.summary) + @(
            $_.runMessages | ForEach-Object { [string]$_.content }
        ) + @(
            $_.parts | ForEach-Object { [string]$_.output }
        )
    } | Where-Object { -not [string]::IsNullOrWhiteSpace($_) })
    if ($turnContent.Count -eq 0) {
        throw "Durable history for conversation $ConversationId contained no task content."
    }
    return ($turnContent -join "`n")
}

function Get-RequiredEvent {
    param([object[]]$Events, [string]$Type)
    $event = $Events | Where-Object { $_.type -eq $Type } | Select-Object -First 1
    if (-not $event) {
        $types = ($Events | ForEach-Object { $_.type }) -join ', '
        throw "缺少事件 $Type；实际事件：$types"
    }
    return $event
}

function Wait-TaskTerminal {
    param([long]$TaskId, [int]$Seconds = 60)
    $deadline = [DateTime]::UtcNow.AddSeconds($Seconds)
    do {
        try {
            $task = Invoke-ApiData -Path "/student/projects/$projectId/agent/tasks/$TaskId"
        } catch {
            $task = $null
        }
        if ($task -and $task.status -in @('completed','failed','cancelled','timeout')) { return $task }
        Start-Sleep -Milliseconds 400
    } while ([DateTime]::UtcNow -lt $deadline)
    throw "任务 $TaskId 在 $Seconds 秒内未进入终态。"
}

function Wait-TaskBySession {
    param([string]$SessionId, [string[]]$Statuses = @(), [int]$Seconds = 30)
    $deadline = [DateTime]::UtcNow.AddSeconds($Seconds)
    do {
        $tasks = @(Invoke-ApiData -Path "/student/projects/$projectId/agent/tasks")
        $task = $tasks | Where-Object { [string]$_.sessionId -eq $SessionId } | Select-Object -First 1
        if ($task -and ($Statuses.Count -eq 0 -or $task.status -in $Statuses)) { return $task }
        Start-Sleep -Milliseconds 200
    } while ([DateTime]::UtcNow -lt $deadline)
    throw "Session $SessionId did not reach the expected task state within $Seconds seconds."
}

function Wait-TaskPendingInteraction {
    param(
        [long]$TaskId,
        [string]$PreviousRequestId = '',
        [int]$Seconds = 60
    )
    $deadline = [DateTime]::UtcNow.AddSeconds($Seconds)
    do {
        $task = Invoke-ApiData -Path "/student/projects/$projectId/agent/tasks/$TaskId"
        $pendingProperty = $task.PSObject.Properties['pendingInteraction']
        $pending = if ($pendingProperty) { $pendingProperty.Value } else { $null }
        if ($task.status -in @('completed','failed','cancelled','timeout')) {
            throw "Task $TaskId reached terminal state $($task.status) before the expected interaction."
        }
        if ($task.status -eq 'waiting_user' -and $pending -and
            [string]$pending.requestId -ne $PreviousRequestId) {
            return $task
        }
        Start-Sleep -Milliseconds 250
    } while ([DateTime]::UtcNow -lt $deadline)
    throw "Task $TaskId did not expose a new waiting_user interaction within $Seconds seconds."
}

function Wait-TaskCompactionState {
    param([long]$TaskId, [string]$Status, [int]$Seconds = 60)
    $deadline = [DateTime]::UtcNow.AddSeconds($Seconds)
    do {
        $task = Invoke-ApiData -Path "/student/projects/$projectId/agent/tasks/$TaskId"
        $compactionsProperty = $task.PSObject.Properties['compactions']
        $compactions = if ($compactionsProperty) { @($compactionsProperty.Value) } else { @() }
        $matching = @($compactions | Where-Object { [string]$_.status -eq $Status } |
            Sort-Object { [long]$_.compactionEpoch })
        if ($matching.Count -gt 0) {
            return [pscustomobject]@{ task = $task; compaction = $matching[-1] }
        }
        if ($task.status -in @('completed','failed','cancelled','timeout')) {
            throw "Task $TaskId reached terminal state $($task.status) before compaction became $Status."
        }
        Start-Sleep -Milliseconds 100
    } while ([DateTime]::UtcNow -lt $deadline)
    throw "Task $TaskId did not expose a $Status compaction within $Seconds seconds."
}

function Get-TaskEvents {
    param([long]$TaskId)
    $response = Invoke-WebRequest -UseBasicParsing -Uri "$baseUrl/student/projects/$projectId/agent/tasks/$TaskId/events?lastEventId=0" -Headers (Get-Headers) -TimeoutSec 20
    return ConvertFrom-AgentSse -Text $response.Content
}

function Wait-TaskEvent {
    param(
        [Parameter(Mandatory)][long]$TaskId,
        [Parameter(Mandatory)][string]$Type,
        [int]$Seconds = 30
    )
    $deadline = [DateTime]::UtcNow.AddSeconds($Seconds)
    do {
        $events = Get-TaskEvents -TaskId $TaskId
        $matching = @($events | Where-Object { [string]$_.type -eq $Type })
        if ($matching.Count -gt 0) { return $events }
        $terminal = @($events | Where-Object { $_.type -in @('RUN_STATE_FAILED', 'RUN_STATE_CANCELLED', 'RUN_STATE_TIMED_OUT') })
        if ($terminal.Count -gt 0) {
            throw "Task $TaskId reached a terminal event before ${Type}: $($terminal[0].type)"
        }
        Start-Sleep -Milliseconds 250
    } while ([DateTime]::UtcNow -lt $deadline)
    throw "Task $TaskId did not persist $Type within $Seconds seconds."
}

function Assert-SameTaskContinuation {
    param([long]$TaskId, [string]$RequiredType)
    $task = Wait-TaskTerminal -TaskId $TaskId
    if ($task.status -ne 'completed') { throw "任务 $TaskId 续跑后状态为 $($task.status)，不是 completed。" }
    $events = Get-TaskEvents -TaskId $TaskId
    Get-RequiredEvent -Events $events -Type $RequiredType | Out-Null
    if (-not ($events | Where-Object { $_.type -in @('DONE','RUN_STATE_COMPLETED') })) {
        throw "任务 $TaskId 没有可回放的完成事件。"
    }
}

function Restart-AcceptanceBackend {
    Stop-AcceptanceBackend
    Start-AcceptanceBackend -Profile 'acceptance,local'
}

try {
    Start-AcceptanceRedis
    Start-AcceptanceDatabase
    Initialize-AcceptanceDatabase
    Start-AcceptanceBackend -Profile 'acceptance,local'
    $evidence.isolatedDatabase = $true

    $username = "accept_$($runId.Substring(0, 16))"
    $password = "A!$([Guid]::NewGuid().ToString('N'))z9"
    $registered = Invoke-ApiData -Path '/auth/register' -Method POST -Anonymous -Body @{
        username = $username; password = $password; displayName = 'Acceptance User'
    }
    $token = [string]$registered.token
    if ([string]::IsNullOrWhiteSpace($token)) { throw '注册响应未返回 JWT。' }

    $project = Invoke-ApiData -Path '/student/projects/empty' -Method POST -Body @{ projectName = "acceptance-$($runId.Substring(0, 8))" }
    $projectId = [int]$project.projectId
    Invoke-ApiData -Path "/student/projects/$projectId/files/item" -Method POST -Body @{
        parentPath = ''
        name = '.labex-acceptance-command-hold.cjs'
        type = 'file'
    } | Out-Null
    Invoke-ApiData -Path "/student/projects/$projectId/files?path=.labex-acceptance-command-hold.cjs" -Method PUT -Body @{
        content = "setTimeout(() => {}, 40000)`n"
    } | Out-Null
    $config = Invoke-ApiData -Path '/student/model-configs' -Method POST -Body @{
        configName = 'Acceptance Scripted'; provider = 'acceptance_scripted'; modelName = 'acceptance-only'
        apiKey = 'acceptance-placeholder-not-a-secret'; baseUrl = 'acceptance://scripted'; maxTokens = 4096; contextWindowTokens = 32768
        temperature = 0.0; isDefault = $true; promptCacheKeyEnabled = $false
        compactionTailTurns = 2; compactionPreserveRecentTokens = 4000
        reasoningEffort = 'medium'; imageInputEnabled = $false
    }
    $configId = [int]$config.configId

    $originalConfigId = $configId
    $unconfiguredConfig = Invoke-ApiData -Path '/student/model-configs' -Method POST -Body @{
        configName = 'Acceptance Unconfigured Context'; provider = 'acceptance_scripted'; modelName = 'acceptance-unconfigured'
        apiKey = 'acceptance-placeholder-not-a-secret'; baseUrl = 'acceptance://scripted'; maxTokens = 4096
        temperature = 0.0; isDefault = $false; promptCacheKeyEnabled = $false
        reasoningEffort = 'medium'; imageInputEnabled = $false
    }
    $unconfiguredConfigId = [int]$unconfiguredConfig.configId
    $configId = $unconfiguredConfigId
    $unconfiguredEvents = Invoke-AgentStream -Message '[acceptance:unconfigured-context] provider must not run'
    $unconfiguredBlock = Get-RequiredEvent -Events $unconfiguredEvents -Type 'CONTEXT_LIMIT_BLOCKED'
    if ($unconfiguredBlock.data.reasonCode -ne 'context_window_unconfigured') {
        throw "Unexpected unconfigured context reason: $($unconfiguredBlock.data.reasonCode)"
    }
    if ($unconfiguredEvents | Where-Object { $_.type -eq 'THINK_DELTA' -and [string]$_.data.delta -like '*Acceptance runtime scenario selected*' }) {
        throw 'Provider was invoked when contextWindowTokens was unconfigured.'
    }
    $evidence.contextWindowUnconfigured = $true
    $configId = $originalConfigId
    Invoke-ApiData -Path "/student/model-configs/$unconfiguredConfigId" -Method DELETE | Out-Null
    $unconfiguredConfigId = $null
    $smallConfig = Invoke-ApiData -Path '/student/model-configs' -Method POST -Body @{
        configName = 'Acceptance Tiny Context'; provider = 'acceptance_scripted'; modelName = 'acceptance-tiny'
        apiKey = 'acceptance-placeholder-not-a-secret'; baseUrl = 'acceptance://scripted'; maxTokens = 1000; contextWindowTokens = 1024
        temperature = 0.0; isDefault = $false; promptCacheKeyEnabled = $false
        reasoningEffort = 'medium'; imageInputEnabled = $false
    }
    $smallConfigId = [int]$smallConfig.configId
    $configId = $smallConfigId
    $blockedEvents = Invoke-AgentStream -Message '[acceptance:static-context] provider must not run'
    $blocked = Get-RequiredEvent -Events $blockedEvents -Type 'CONTEXT_LIMIT_BLOCKED'
    if ($blockedEvents | Where-Object { $_.type -eq 'THINK_DELTA' -and [string]$_.data.delta -like '*Acceptance runtime scenario selected*' }) { throw 'Provider was invoked after static context admission blocked the request.' }
    if ($blocked.data.reasonCode -notlike 'static_context_*') { throw "Unexpected static context blocker reason: $($blocked.data.reasonCode)" }
    $evidence.staticContextBlocked = $true
    $configId = $originalConfigId
    Invoke-ApiData -Path "/student/model-configs/$smallConfigId" -Method DELETE | Out-Null
    $smallConfigId = $null

    $textFallbackEvents = Invoke-AgentStream -Message '[acceptance:text-tool-fallback] strict envelope execution'
    $textFallbackVisible = (($textFallbackEvents | Where-Object { $_.type -eq 'FINAL_DELTA' } |
        ForEach-Object { [string]$_.data.delta }) -join '')
    if ($textFallbackVisible -match '(?i)<\s*(?:minimax:)?(?:tool_call|invoke)\b') {
        throw 'Explicit text tool-call envelope leaked into visible FINAL_DELTA projection.'
    }
    $textFallbackExposure = Get-RequiredEvent -Events $textFallbackEvents -Type 'TOOL_EXPOSURE'
    if (-not (@($textFallbackExposure.data.definitions | Where-Object { [string]$_.name -eq 'read_file' }).Count -eq 1)) {
        throw 'Strict text fallback scenario does not match the task durable TOOL_EXPOSURE snapshot.'
    }
    $textFallbackCall = Get-RequiredEvent -Events $textFallbackEvents -Type 'TOOL_CALL'
    if ([string]$textFallbackCall.data.tool -ne 'read_file') {
        throw "Strict text fallback executed the wrong tool: $($textFallbackCall.data.tool)"
    }
    if ([string]$textFallbackCall.data.toolCallId -notlike 'recovered:v1:*') {
        throw "Strict text fallback did not use a deterministic recovered identity: $($textFallbackCall.data.toolCallId)"
    }
    if ($textFallbackEvents | Where-Object { $_.type -in @('COMMAND_APPROVAL_REQUIRED', 'PERMISSION_ASK') }) {
        throw 'Read-only strict text fallback unexpectedly requested approval.'
    }
    $textFallbackObserve = $textFallbackEvents | Where-Object {
        $_.type -eq 'OBSERVE' -and [string]$_.data.tool -eq 'read_file' -and [bool]$_.data.success
    } | Select-Object -First 1
    if (-not $textFallbackObserve) {
        throw 'Strict text fallback did not execute read_file through the production tool pipeline.'
    }
    $textFallbackTaskId = [long]$textFallbackCall.data.taskId
    $textFallbackTask = Wait-TaskTerminal -TaskId $textFallbackTaskId
    if ($textFallbackTask.status -ne 'completed') {
        throw "Strict text fallback task ended as $($textFallbackTask.status)."
    }
    $textFallbackSnapshot = Invoke-ApiData -Path "/student/projects/$projectId/agent/tasks/$textFallbackTaskId"
    $textFallbackPart = @($textFallbackSnapshot.parts) | Where-Object {
        [string]$_.partType -eq 'tool' -and
        [string]$_.toolCallId -eq [string]$textFallbackCall.data.toolCallId -and
        [string]$_.tool -eq 'read_file' -and [string]$_.status -eq 'completed'
    } | Select-Object -First 1
    if (-not $textFallbackPart) {
        throw 'Strict text fallback has no completed durable Tool Part with the recovered identity.'
    }
    $evidence.strictTextToolFallback = $true

    $nativeInputEvents = Invoke-AgentStream -Message '[acceptance:native-tool-input] reject malformed native arguments'
    $nativeCalls = @($nativeInputEvents | Where-Object { $_.type -eq 'TOOL_CALL' } |
        Sort-Object { [int]$_.data.toolCallIndex })
    if ($nativeCalls.Count -ne 2) {
        throw "Native input gate scenario expected 2 tool calls, got $($nativeCalls.Count)."
    }
    if ([string]$nativeCalls[0].data.toolCallId -ne 'acceptance-native-invalid' -or
        [string]$nativeCalls[1].data.toolCallId -ne 'acceptance-native-valid') {
        throw 'Native input gate did not preserve original batch identities and order.'
    }
    if ([string]$nativeCalls[0].data.tool -ne 'read_file' -or [string]$nativeCalls[1].data.tool -ne 'read_file') {
        throw 'Native input gate scenario does not match the task read_file tool exposure.'
    }
    $nativeInputExposure = Get-RequiredEvent -Events $nativeInputEvents -Type 'TOOL_EXPOSURE'
    if (-not (@($nativeInputExposure.data.definitions | Where-Object { [string]$_.name -eq 'read_file' }).Count -eq 1)) {
        throw 'Native input gate scenario does not match the task durable TOOL_EXPOSURE snapshot.'
    }
    if ($nativeInputEvents | Where-Object { $_.type -in @('COMMAND_APPROVAL_REQUIRED', 'PERMISSION_ASK') }) {
        throw 'Rejected read-only native input unexpectedly requested approval.'
    }
    $invalidExecution = $nativeInputEvents | Where-Object {
        $_.type -eq 'TOOL_EXECUTION_STARTED' -and
        [string]$_.data.toolCallId -eq 'acceptance-native-invalid'
    } | Select-Object -First 1
    if ($invalidExecution) {
        throw 'Malformed native arguments crossed the admission boundary and started tool execution.'
    }
    $validExecution = $nativeInputEvents | Where-Object {
        $_.type -eq 'TOOL_EXECUTION_STARTED' -and
        [string]$_.data.toolCallId -eq 'acceptance-native-valid'
    } | Select-Object -First 1
    if (-not $validExecution) {
        throw 'The valid call after a malformed native call did not execute.'
    }
    $nativeTaskId = [long]$nativeCalls[0].data.taskId
    $nativeTask = Wait-TaskTerminal -TaskId $nativeTaskId
    if ($nativeTask.status -ne 'failed') {
        throw "Native input gate did not preserve the unresolved malformed-call failure: $($nativeTask.status)."
    }
    $nativeCompletionEvidence = Get-RequiredEvent -Events $nativeInputEvents -Type 'COMPLETION_EVIDENCE'
    if ([bool]$nativeCompletionEvidence.data.satisfied) {
        throw 'Native input gate incorrectly marked completion evidence satisfied after a malformed call.'
    }
    if (@($nativeCompletionEvidence.data.unresolvedToolFailures).Count -lt 1) {
        throw 'Native input gate completion evidence omitted the unresolved malformed-call failure.'
    }
    $failedToolCriterion = @($nativeCompletionEvidence.data.criteria | Where-Object {
        [string]$_.code -eq 'tool_execution_failures' -and -not [bool]$_.satisfied
    })
    if ($failedToolCriterion.Count -ne 1) {
        throw 'Native input gate completion evidence did not mark the tool execution failure criterion unsatisfied.'
    }
    if (-not ($nativeInputEvents | Where-Object { $_.type -eq 'RUN_STATE_FAILED' })) {
        throw 'Native input gate did not persist the authoritative failed terminal state.'
    }
    $directNativeFailure = $nativeInputEvents | Where-Object { $_.type -eq 'RUN_STATE_FAILED' } | Select-Object -First 1
    $nativeDurableEvents = Get-TaskEvents -TaskId $nativeTaskId
    $durableNativeFailures = @($nativeDurableEvents | Where-Object { $_.type -eq 'RUN_STATE_FAILED' })
    if ($durableNativeFailures.Count -ne 1 -or
        [string]$directNativeFailure.eventId -ne [string]$durableNativeFailures[0].eventId) {
        throw 'Malformed native batch direct and durable failure projections do not identify the same single event.'
    }
    $nativeFailureTransition = $durableNativeFailures[0].data.transition
    if (-not $nativeFailureTransition -or $nativeFailureTransition.previousState -ne 'running' -or
        $nativeFailureTransition.nextState -ne 'failed' -or
        $nativeFailureTransition.actor -ne 'agent_run_lifecycle' -or
        $nativeFailureTransition.reason -ne 'RUN_STATE_FAILED' -or
        -not $nativeFailureTransition.stateChanged -or
        [long]$nativeFailureTransition.executionEpoch -lt 1) {
        throw 'Malformed native batch failure is missing the canonical lifecycle transition audit.'
    }
    $nativeSnapshot = Invoke-ApiData -Path "/student/projects/$projectId/agent/tasks/$nativeTaskId"
    $invalidPart = @($nativeSnapshot.parts) | Where-Object {
        [string]$_.partType -eq 'tool' -and
        [string]$_.toolCallId -eq 'acceptance-native-invalid'
    } | Select-Object -First 1
    $validPart = @($nativeSnapshot.parts) | Where-Object {
        [string]$_.partType -eq 'tool' -and
        [string]$_.toolCallId -eq 'acceptance-native-valid'
    } | Select-Object -First 1
    if (-not $invalidPart -or [string]$invalidPart.status -ne 'error') {
        throw 'Malformed native arguments did not produce an error Tool Part.'
    }
    if (-not $validPart -or [string]$validPart.status -ne 'completed') {
        throw 'Valid native call did not produce a completed Tool Part.'
    }
    if ([string]$invalidPart.tool -ne 'read_file' -or [string]$validPart.tool -ne 'read_file') {
        throw 'Native input gate durable Tool Parts do not preserve the exposed read_file identity.'
    }
    $invalidPartJson = $invalidPart | ConvertTo-Json -Depth 8 -Compress
    if ($invalidPartJson -like '*{\"path\":*') {
        throw 'Malformed raw native arguments leaked into the durable public Tool Part.'
    }
    if ([long]$invalidPart.partId -ge [long]$validPart.partId) {
        throw 'Native tool batch durable insertion order no longer matches the provider toolCallIndex order.'
    }
    $evidence.authoritativeFailureProjection = $true
    $evidence.nativeToolInputGate = $true

    $completionStreamEvents = Invoke-AgentStream -Message '[acceptance:evidence] persist completion evidence'
    $completionTaskId = [long](($completionStreamEvents | Where-Object { $_.data.taskId } | Select-Object -First 1).data.taskId)
    $completionExposure = Get-RequiredEvent -Events $completionStreamEvents -Type 'TOOL_EXPOSURE'
    $completionExposedTools = @($completionExposure.data.definitions | ForEach-Object { [string]$_.name })
    if ($completionExposure.data.runtimeProfile -ne 'labex-native' -or
        $completionExposure.data.mode -ne 'build' -or
        $completionExposedTools -notcontains 'shell' -or
        $completionExposedTools -contains 'run_tests') {
        throw "Completion evidence scenario does not match durable labex-native build exposure: $($completionExposedTools -join ', ')"
    }
    $completionApproval = $completionStreamEvents | Where-Object { $_.type -eq 'COMMAND_APPROVAL_REQUIRED' } | Select-Object -First 1
    if ($completionApproval) {
        $completionApprovalId = [string]$completionApproval.data.approvalId
        $completionTaskId = [long]$completionApproval.data.taskId
        Invoke-ApiData -Path "/student/projects/$projectId/agent/command-approvals/$completionApprovalId/decision" -Method POST -Body @{
            action = 'approve'; decisionIdempotencyKey = [Guid]::NewGuid().ToString()
        } | Out-Null
        Invoke-ApiData -Path "/student/projects/$projectId/agent/command-approvals/$completionApprovalId/execute" -Method POST | Out-Null
        $completionState = Wait-TaskTerminal -TaskId $completionTaskId
        if ($completionState.status -ne 'completed') { throw "Completion evidence task $completionTaskId status is $($completionState.status)." }
    }
    $directCompletedState = $completionStreamEvents | Where-Object { $_.type -eq 'RUN_STATE_COMPLETED' } | Select-Object -First 1
    $directTransition = $null
    if ($directCompletedState -and $directCompletedState.data -and
        $directCompletedState.data.PSObject.Properties['transition']) {
        $directTransition = $directCompletedState.data.transition
    }
    if (-not $completionApproval) {
        if (-not $directCompletedState -or -not $directTransition -or -not $directCompletedState.eventId) {
            throw 'Direct completion stream did not project the authoritative persisted RUN_STATE_COMPLETED event.'
        }
    }
    $completionEvents = Get-TaskEvents -TaskId $completionTaskId
    $completionEvent = Get-RequiredEvent -Events $completionEvents -Type 'COMPLETION_EVIDENCE'
    $durableCompletedStates = @($completionEvents | Where-Object { $_.type -eq 'RUN_STATE_COMPLETED' })
    if ($durableCompletedStates.Count -ne 1) {
        throw "Expected exactly one durable RUN_STATE_COMPLETED event, found $($durableCompletedStates.Count)."
    }
    $completedState = $durableCompletedStates[0]
    if (-not $completedState.data.transition) {
        throw "Durable task events contain no audited RUN_STATE_COMPLETED transition: $(($completionEvents | ForEach-Object { $_.type }) -join ', ')"
    }
    if ($directCompletedState -and [string]$directCompletedState.eventId -ne [string]$completedState.eventId) {
        throw "Direct and durable completion events use different sequence IDs: direct=$($directCompletedState.eventId), durable=$($completedState.eventId)."
    }
    $transition = $completedState.data.transition
    if (-not $transition -or $transition.previousState -ne 'running' -or $transition.nextState -ne 'completed' -or
        $transition.actor -ne 'agent_run_lifecycle' -or $transition.reason -ne 'RUN_STATE_COMPLETED' -or
        -not $transition.stateChanged -or [long]$transition.executionEpoch -lt 1) {
        throw "Completed state event is missing canonical lifecycle transition audit: $($completedState.data | ConvertTo-Json -Compress -Depth 8)"
    }
    $evidence.lifecycleTransitionAudit = $true
    $evidence.singleAuthoritativeTerminalEvent = $true
    if (-not [bool]$completionEvent.data.satisfied) { throw 'Completion evidence was not satisfied.' }
    $completionTypes = @($completionEvents | ForEach-Object { $_.type })
    if ([array]::IndexOf($completionTypes, 'COMPLETION_EVIDENCE') -gt [array]::IndexOf($completionTypes, 'RUN_STATE_COMPLETED')) {
        throw 'COMPLETION_EVIDENCE must precede RUN_STATE_COMPLETED.'
    }
    $persistedEvidence = Invoke-ApiData -Path "/student/projects/$projectId/agent/tasks/$completionTaskId/completion-evidence"
    if (-not [bool]$persistedEvidence.satisfied) { throw 'Completion evidence API did not return satisfied evidence.' }
    if (@($persistedEvidence.successfulVerifications | Where-Object { [string]$_ -match '^npm test \(exit 0\)$' }).Count -ne 1) {
        throw "Completion evidence did not contain the successful npm test result: $($persistedEvidence.successfulVerifications -join ', ')"
    }
    $completionSnapshot = Invoke-ApiData -Path "/student/projects/$projectId/agent/tasks/$completionTaskId"
    $completionShellParts = @($completionSnapshot.parts | Where-Object {
        [string]$_.partType -eq 'tool' -and [string]$_.tool -eq 'shell' -and
        [string]$_.status -eq 'completed' -and [string]$_.input -match 'npm test' -and
        [string]$_.output -match 'exit=0'
    })
    if ($completionShellParts.Count -ne 1) {
        throw "Expected one completed durable npm test shell Tool Part, found $($completionShellParts.Count)."
    }
    $evidence.completionEvidence = $true

    # 人为删除一个已发布生命周期事件的 transcript 投影，再复用原 outbox 验证真实调度器能够幂等修复。
    $repairSequence = [long]$completedState.eventId
    $repairMessageKey = "event:run_state_completed:$repairSequence"
    $repairPartKey = "lifecycle:$repairSequence"
    $beforeRepair = Invoke-ApiData -Path "/student/projects/$projectId/agent/tasks/$completionTaskId"
    $beforeMessages = @($beforeRepair.runMessages | Where-Object { [string]$_.messageKey -eq $repairMessageKey })
    $beforeParts = @($beforeRepair.parts | Where-Object { [string]$_.partKey -eq $repairPartKey })
    if ($beforeMessages.Count -ne 1 -or $beforeParts.Count -ne 1) {
        throw "Transcript repair fixture was not unique before fault injection: messages=$($beforeMessages.Count), parts=$($beforeParts.Count)."
    }
    $repairSql = @"
DELETE FROM t_agent_run_part WHERE task_id = $completionTaskId AND part_key = '$repairPartKey';
DELETE FROM t_agent_run_message WHERE task_id = $completionTaskId AND message_key = '$repairMessageKey';
UPDATE t_agent_run_outbox
SET status = 'pending', attempts = 0, available_time = CURRENT_TIMESTAMP, published_time = NULL
WHERE event_id = (
    SELECT event_id FROM t_agent_run_event
    WHERE task_id = $completionTaskId AND sequence_number = $repairSequence AND event_type = 'RUN_STATE_COMPLETED'
);
"@
    Invoke-AcceptanceSql -Sql $repairSql | Out-Null
    $repairDeadline = [DateTime]::UtcNow.AddSeconds(15)
    $repairedProjection = $null
    while ([DateTime]::UtcNow -lt $repairDeadline) {
        $candidateProjection = Invoke-ApiData -Path "/student/projects/$projectId/agent/tasks/$completionTaskId"
        $candidateMessages = @($candidateProjection.runMessages | Where-Object { [string]$_.messageKey -eq $repairMessageKey })
        $candidateParts = @($candidateProjection.parts | Where-Object { [string]$_.partKey -eq $repairPartKey })
        if ($candidateMessages.Count -eq 1 -and $candidateParts.Count -eq 1 -and
            [string]$candidateParts[0].messageId -eq [string]$candidateMessages[0].messageId) {
            $repairedProjection = $candidateProjection
            break
        }
        Start-Sleep -Milliseconds 250
    }
    if (-not $repairedProjection) {
        throw "Outbox did not rebuild the deleted RunMessage/RunPart projection for task $completionTaskId."
    }
    $evidence.outboxTranscriptRepair = $true

    # 让同一 task 的后续终态事件先到 available_time，验证真实 outbox 调度器仍按 sequence 发布。
    $terminalEventsConsecutive = Get-AcceptanceSqlScalar -Sql @"
SELECT CASE WHEN
    (SELECT MAX(sequence_number) FROM t_agent_run_event
     WHERE task_id = $completionTaskId AND event_type = 'RUN_STATE_COMPLETED') =
    (SELECT MAX(sequence_number) FROM t_agent_run_event
     WHERE task_id = $completionTaskId AND event_type = 'FINAL') + 1
THEN 1 ELSE 0 END;
"@
    if ($terminalEventsConsecutive -ne 1) {
        throw "Outbox ordering fixture requires FINAL immediately before RUN_STATE_COMPLETED for task $completionTaskId."
    }
    $outboxSequenceFaultSql = @"
UPDATE t_agent_run_outbox
SET status = 'pending', attempts = 0,
    available_time = DATEADD('SECOND', 3, CURRENT_TIMESTAMP), published_time = NULL
WHERE event_id = (
    SELECT MAX(event_id) FROM t_agent_run_event
    WHERE task_id = $completionTaskId AND event_type = 'FINAL'
);
UPDATE t_agent_run_outbox
SET status = 'pending', attempts = 0,
    available_time = CURRENT_TIMESTAMP, published_time = NULL
WHERE event_id = (
    SELECT MAX(event_id) FROM t_agent_run_event
    WHERE task_id = $completionTaskId AND event_type = 'RUN_STATE_COMPLETED'
);
"@
    Invoke-AcceptanceSql -Sql $outboxSequenceFaultSql | Out-Null
    $outboxOrderDeadline = [DateTime]::UtcNow.AddSeconds(15)
    $publishedTerminalOutboxes = 0L
    while ([DateTime]::UtcNow -lt $outboxOrderDeadline) {
        $publishedTerminalOutboxes = Get-AcceptanceSqlScalar -Sql @"
SELECT COUNT(*)
FROM t_agent_run_outbox outbox
INNER JOIN t_agent_run_event run_event ON run_event.event_id = outbox.event_id
WHERE run_event.task_id = $completionTaskId
  AND run_event.event_type IN ('FINAL', 'RUN_STATE_COMPLETED')
  AND outbox.status = 'published';
"@
        if ($publishedTerminalOutboxes -eq 2L) { break }
        Start-Sleep -Milliseconds 250
    }
    if ($publishedTerminalOutboxes -ne 2L) {
        throw "Outbox sequence fault injection did not republish both terminal events for task $completionTaskId."
    }
    $outboxSequenceOrdered = Get-AcceptanceSqlScalar -Sql @"
SELECT CASE WHEN
    MAX(CASE WHEN run_event.event_type = 'FINAL' THEN outbox.published_time END) <=
    MAX(CASE WHEN run_event.event_type = 'RUN_STATE_COMPLETED' THEN outbox.published_time END)
THEN 1 ELSE 0 END
FROM t_agent_run_outbox outbox
INNER JOIN t_agent_run_event run_event ON run_event.event_id = outbox.event_id
WHERE run_event.task_id = $completionTaskId
  AND run_event.event_type IN ('FINAL', 'RUN_STATE_COMPLETED');
"@
    if ($outboxSequenceOrdered -ne 1L) {
        throw "Later terminal outbox was published before its FINAL predecessor for task $completionTaskId."
    }
    $evidence.outboxSequenceFence = $true

    $postconditionEvents = Invoke-AgentStream -Message '[acceptance:workspace-postcondition] preserve server evidence'
    $postconditionTaskId = [long](($postconditionEvents | Where-Object { $_.data.taskId } | Select-Object -First 1).data.taskId)
    $postconditionTask = Wait-TaskTerminal -TaskId $postconditionTaskId
    if ($postconditionTask.status -ne 'completed') {
        throw "Server-observed workspace postcondition did not permit completion: $($postconditionTask.status)."
    }
    $postconditionEvidence = Get-RequiredEvent -Events $postconditionEvents -Type 'COMPLETION_EVIDENCE'
    if (-not [bool]$postconditionEvidence.data.satisfied -or
        @($postconditionEvidence.data.changedFiles | Where-Object { [string]$_ -eq 'postcondition-acceptance.txt' }).Count -ne 1 -or
        @($postconditionEvidence.data.successfulVerifications | Where-Object { [string]$_ -match 'workspace postcondition' }).Count -ne 0) {
        throw 'Completion evidence did not distinguish server-observed postcondition from command verification.'
    }
    $postconditionCompleted = @($postconditionEvents | Where-Object { $_.type -eq 'RUN_STATE_COMPLETED' })
    if ($postconditionCompleted.Count -ne 1) {
        throw "Expected one authoritative completed event after workspace postcondition, found $($postconditionCompleted.Count)."
    }
    $postconditionDurableEvents = Get-TaskEvents -TaskId $postconditionTaskId
    $postconditionDurableCompleted = @($postconditionDurableEvents | Where-Object { $_.type -eq 'RUN_STATE_COMPLETED' })
    $postconditionDurableEvidence = Get-RequiredEvent -Events $postconditionDurableEvents -Type 'COMPLETION_EVIDENCE'
    if ($postconditionDurableCompleted.Count -ne 1 -or
        [string]$postconditionCompleted[0].eventId -ne [string]$postconditionDurableCompleted[0].eventId -or
        [array]::IndexOf(@($postconditionDurableEvents | ForEach-Object { $_.type }), 'COMPLETION_EVIDENCE') -gt
            [array]::IndexOf(@($postconditionDurableEvents | ForEach-Object { $_.type }), 'RUN_STATE_COMPLETED') -or
        -not [bool]$postconditionDurableEvidence.data.satisfied) {
        throw 'Direct and durable workspace postcondition completion evidence is inconsistent.'
    }
    $postconditionSnapshot = Invoke-ApiData -Path "/student/projects/$projectId/agent/tasks/$postconditionTaskId"
    $postconditionPart = @($postconditionSnapshot.parts | Where-Object {
        [string]$_.partType -eq 'tool' -and
        [string]$_.toolCallId -eq 'acceptance-workspace-postcondition-write'
    }) | Select-Object -First 1
    if (-not $postconditionPart -or [string]$postconditionPart.status -ne 'completed') {
        throw 'Server-observed workspace write is missing its completed durable Tool Part.'
    }
    $postconditionPartMetadata = [string]$postconditionPart.metadata | ConvertFrom-Json
    $postconditionMutation = $postconditionPartMetadata.workspaceMutation
    $postconditionTarget = @($postconditionMutation.targets | Where-Object {
        [string]$_.path -eq 'postcondition-acceptance.txt'
    }) | Select-Object -First 1
    $postconditionVerification = $postconditionPartMetadata.workspaceVerification
    if ($postconditionMutation.state -ne 'applied' -or
        $postconditionVerification.state -ne 'verified' -or
        -not $postconditionTarget -or
        -not [bool]$postconditionTarget.after.verified -or
        [string]$postconditionTarget.after.sha256 -notmatch '^[0-9a-f]{64}$' -or
        [long]$postconditionTarget.after.bytes -le 0) {
        throw 'Durable Tool Part omitted server-observed workspace postcondition hash/byte evidence.'
    }
    $evidence.workspacePostconditionCompletion = $true

    $questionEvents = Invoke-AgentStream -Message '[acceptance:question] restart recovery'
    $questionTask = $questionEvents | Where-Object {
        $dataProperty = $_.PSObject.Properties['data']
        $dataProperty -and $dataProperty.Value -and $dataProperty.Value.PSObject.Properties['taskId']
    } | Select-Object -First 1
    if (-not $questionTask) { throw 'Question stream did not identify its task.' }
    $questionTaskId = [long]$questionTask.data.taskId
    $questionEvents = Wait-TaskEvent -TaskId $questionTaskId -Type 'USER_QUESTION' -Seconds $TimeoutSeconds
    $question = Get-RequiredEvent -Events $questionEvents -Type 'USER_QUESTION'
    Restart-AcceptanceBackend
    Invoke-ApiData -Path "/student/projects/$projectId/agent/question/reply" -Method POST -Body @{
        requestId = [string]$question.data.requestId; action = 'answer'; answer = '继续真实验收'
    } | Out-Null
    Assert-SameTaskContinuation -TaskId $questionTaskId -RequiredType 'USER_QUESTION'
    $evidence.questionRestart = $true

    $durablePlanEvents = Invoke-AgentStream -Message '[acceptance:durable-plan] restart recovery'
    $durablePlanQuestion = $durablePlanEvents | Where-Object { $_.data.taskId } | Select-Object -First 1
    if (-not $durablePlanQuestion) { throw 'Durable plan stream did not identify its task.' }
    $durablePlanTaskId = [long]$durablePlanQuestion.data.taskId
    $durablePlanEvents = Wait-TaskEvent -TaskId $durablePlanTaskId -Type 'USER_QUESTION' -Seconds $TimeoutSeconds
    $durablePlanQuestion = Get-RequiredEvent -Events $durablePlanEvents -Type 'USER_QUESTION'
    $durablePlanTaskBeforeRestart = Invoke-ApiData -Path "/student/projects/$projectId/agent/tasks/$durablePlanTaskId"
    if ([string]$durablePlanTaskBeforeRestart.status -ne 'waiting_user') {
        throw "Durable plan task $durablePlanTaskId was $($durablePlanTaskBeforeRestart.status) before restart."
    }
    $durablePlanExposure = Get-RequiredEvent -Events $durablePlanEvents -Type 'TOOL_EXPOSURE'
    if (-not (@($durablePlanExposure.data.definitions | Where-Object { [string]$_.name -eq 'todo_write' }).Count -eq 1) -or
        @($durablePlanExposure.data.definitions | Where-Object { [string]$_.name -eq 'create_plan' }).Count -ne 0) {
        throw 'Durable plan scenario does not match the exposed todo_write tool contract.'
    }
    $durablePlanEpochBefore = Get-AcceptanceSqlScalar -Sql "SELECT execution_epoch FROM t_agent_task WHERE task_id = $durablePlanTaskId"
    $durablePlanRowsBefore = Get-AcceptanceSqlScalar -Sql (
        "SELECT COUNT(*) FROM t_agent_run_plan_item WHERE task_id = $durablePlanTaskId " +
        "AND plan_revision = 1 AND execution_epoch = $durablePlanEpochBefore")
    $durablePlanEventsBefore = Get-AcceptanceSqlScalar -Sql (
        "SELECT COUNT(*) FROM t_agent_run_event WHERE task_id = $durablePlanTaskId AND event_type = 'PLAN_UPDATE' " +
        "AND idempotency_key = 'plan-update:${durablePlanTaskId}:1'")
    if ($durablePlanRowsBefore -ne 2 -or $durablePlanEventsBefore -ne 1) {
        throw "Durable plan did not commit two revision-1 rows and one PLAN_UPDATE before restart: rows=$durablePlanRowsBefore events=$durablePlanEventsBefore"
    }

    $durablePlanConversationId = [string]$durablePlanTaskBeforeRestart.conversationId
    $checkpointCandidates = @(Get-ChildItem -LiteralPath $workspaceRoot -Recurse -File -Filter "$durablePlanTaskId.json" |
        Where-Object { $_.FullName -like '*\.labex\agent-checkpoints\*' })
    if ($checkpointCandidates.Count -ne 0) {
        throw "New durable-plan task $durablePlanTaskId still wrote retired workspace checkpoints: $($checkpointCandidates.FullName -join ', ')"
    }
    Restart-AcceptanceBackend
    Invoke-ApiData -Path "/student/projects/$projectId/agent/question/reply" -Method POST -Body @{
        requestId = [string]$durablePlanQuestion.data.requestId; action = 'answer'; answer = 'Continue durable plan'
    } | Out-Null
    Assert-SameTaskContinuation -TaskId $durablePlanTaskId -RequiredType 'USER_QUESTION'

    $durablePlanEpochAfter = Get-AcceptanceSqlScalar -Sql "SELECT execution_epoch FROM t_agent_task WHERE task_id = $durablePlanTaskId"
    $durablePlanRowsAfter = Get-AcceptanceSqlScalar -Sql (
        "SELECT COUNT(*) FROM t_agent_run_plan_item WHERE task_id = $durablePlanTaskId " +
        "AND plan_revision = 3 AND execution_epoch = $durablePlanEpochAfter AND status = 'completed'")
    $durablePlanPositions = Get-AcceptanceSqlScalar -Sql (
        "SELECT COUNT(DISTINCT position) FROM t_agent_run_plan_item WHERE task_id = $durablePlanTaskId")
    $durablePlanEventCount = Get-AcceptanceSqlScalar -Sql (
        "SELECT COUNT(*) FROM t_agent_run_event WHERE task_id = $durablePlanTaskId AND event_type = 'PLAN_UPDATE'")
    if ($durablePlanEpochAfter -le $durablePlanEpochBefore -or $durablePlanRowsAfter -ne 2 -or
        $durablePlanPositions -ne 2 -or $durablePlanEventCount -ne 3) {
        throw "Durable plan did not recover under a new epoch and finish revision 3: beforeEpoch=$durablePlanEpochBefore afterEpoch=$durablePlanEpochAfter rows=$durablePlanRowsAfter positions=$durablePlanPositions events=$durablePlanEventCount"
    }
    foreach ($revision in 1..3) {
        $revisionEvents = Get-AcceptanceSqlScalar -Sql (
            "SELECT COUNT(*) FROM t_agent_run_event WHERE task_id = $durablePlanTaskId " +
            "AND event_type = 'PLAN_UPDATE' AND idempotency_key = 'plan-update:${durablePlanTaskId}:$revision'")
        if ($revisionEvents -ne 1) {
            throw "Durable plan revision $revision did not have exactly one stable PLAN_UPDATE event."
        }
    }

    $durablePlanHistory = Invoke-ApiData -Path "/student/projects/$projectId/agent/conversations/$durablePlanConversationId/messages?limit=50"
    $durablePlanTurn = @($durablePlanHistory.turns | Where-Object { [long]$_.taskId -eq $durablePlanTaskId })
    $durablePlanHistoryEvents = @($durablePlanTurn.events | Where-Object { [string]$_.eventType -eq 'PLAN_UPDATE' })
    if ($durablePlanTurn.Count -ne 1 -or $durablePlanHistoryEvents.Count -ne 3) {
        throw "Durable history did not replay all three plan revisions for task $durablePlanTaskId."
    }
    $durablePlanFinalEvent = $durablePlanHistoryEvents | Sort-Object sequence | Select-Object -Last 1
    $durablePlanFinalItems = @($durablePlanFinalEvent.data.plan)
    if ([long]$durablePlanFinalEvent.data.planRevision -ne 3 -or $durablePlanFinalItems.Count -ne 2 -or
        @($durablePlanFinalItems | Where-Object { -not [bool]$_.completed }).Count -ne 0) {
        throw "Durable history final plan projection was not revision 3 with two completed items."
    }
    $evidence.durablePlanRestart = $true
    $evidence.durablePlanCheckpointIndependent = $true
    $evidence.durablePlanTaskId = $durablePlanTaskId
    $evidence.durablePlanRevision = 3

    $durableProgressEvents = Invoke-AgentStream -Message '[acceptance:durable-progress] rebuild execution progress'
    $durableProgressQuestion = Get-RequiredEvent -Events $durableProgressEvents -Type 'USER_QUESTION'
    $durableProgressTaskId = [long]$durableProgressQuestion.data.taskId
    $durableProgressBefore = Invoke-ApiData -Path "/student/projects/$projectId/agent/tasks/$durableProgressTaskId"
    if ([string]$durableProgressBefore.status -ne 'waiting_user') {
        throw "Durable execution progress task $durableProgressTaskId was $($durableProgressBefore.status) before restart."
    }
    $durableProgressEpochBefore = Get-AcceptanceSqlScalar -Sql "SELECT execution_epoch FROM t_agent_task WHERE task_id = $durableProgressTaskId"
    $durableWriteParts = Get-AcceptanceSqlScalar -Sql (
        "SELECT COUNT(*) FROM t_agent_run_part WHERE task_id = $durableProgressTaskId " +
        "AND part_type = 'tool' AND tool_name = 'write_file' AND status = 'completed' " +
        "AND output_text LIKE '%durable-progress.txt%'")
    $durableWaitingQuestions = Get-AcceptanceSqlScalar -Sql (
        "SELECT COUNT(*) FROM t_agent_run_part WHERE task_id = $durableProgressTaskId " +
        "AND part_type = 'tool' AND tool_name = 'question' AND status = 'waiting_user'")
    $durableProgressMigrations = Get-AcceptanceSqlScalar -Sql (
        "SELECT COUNT(*) FROM t_agent_run_event WHERE task_id = $durableProgressTaskId " +
        "AND event_type = 'RUN_PROGRESS_MIGRATED'")
    if ($durableWriteParts -ne 1 -or $durableWaitingQuestions -ne 1 -or $durableProgressMigrations -ne 0) {
        throw "Durable execution progress facts were incomplete before restart: writes=$durableWriteParts waitingQuestions=$durableWaitingQuestions migrations=$durableProgressMigrations"
    }

    $durableProgressCheckpoints = @(Get-ChildItem -LiteralPath $workspaceRoot -Recurse -File -Filter "$durableProgressTaskId.json" |
        Where-Object { $_.FullName -like '*\.labex\agent-checkpoints\*' })
    if ($durableProgressCheckpoints.Count -ne 0) {
        throw "New execution-progress task $durableProgressTaskId still wrote retired checkpoints."
    }

    $directProgressIds = @($durableProgressEvents | Where-Object { $_.PSObject.Properties['eventId'] -and $_.eventId } | ForEach-Object { [long]$_.eventId })
    if ($directProgressIds.Count -lt 3) {
        throw "Durable execution progress direct stream exposed too few durable IDs: $($directProgressIds -join ', ')"
    }
    for ($index = 1; $index -lt $directProgressIds.Count; $index++) {
        if ($directProgressIds[$index] -le $directProgressIds[$index - 1]) {
            throw "Durable execution progress direct SSE IDs were not strictly increasing: $($directProgressIds -join ', ')"
        }
    }
    $durableProgressReplayBefore = Get-TaskEvents -TaskId $durableProgressTaskId
    $firstDirectId = $directProgressIds[0]
    $lastDirectId = $directProgressIds[$directProgressIds.Count - 1]
    $replayedDirectRange = @($durableProgressReplayBefore | Where-Object {
        $_.PSObject.Properties['eventId'] -and $_.eventId -and
        [long]$_.eventId -ge $firstDirectId -and [long]$_.eventId -le $lastDirectId
    } | ForEach-Object { [long]$_.eventId })
    if ($replayedDirectRange.Count -ne $directProgressIds.Count) {
        throw "Direct SSE skipped committed events in range ${firstDirectId}-${lastDirectId}: direct=$($directProgressIds -join ', ') replay=$($replayedDirectRange -join ', ')"
    }
    for ($index = 0; $index -lt $directProgressIds.Count; $index++) {
        if ($directProgressIds[$index] -ne $replayedDirectRange[$index]) {
            throw "Direct SSE order diverged from durable replay at index ${index}: direct=$($directProgressIds -join ', ') replay=$($replayedDirectRange -join ', ')"
        }
    }

    Restart-AcceptanceBackend
    Invoke-ApiData -Path "/student/projects/$projectId/agent/question/reply" -Method POST -Body @{
        requestId = [string]$durableProgressQuestion.data.requestId
        action = 'answer'
        answer = 'Continue durable progress'
    } | Out-Null
    Assert-SameTaskContinuation -TaskId $durableProgressTaskId -RequiredType 'USER_QUESTION'

    $durableProgressAfter = Invoke-ApiData -Path "/student/projects/$projectId/agent/tasks/$durableProgressTaskId"
    $durableProgressEpochAfter = Get-AcceptanceSqlScalar -Sql "SELECT execution_epoch FROM t_agent_task WHERE task_id = $durableProgressTaskId"
    $durableReadParts = Get-AcceptanceSqlScalar -Sql (
        "SELECT COUNT(*) FROM t_agent_run_part WHERE task_id = $durableProgressTaskId " +
        "AND part_type = 'tool' AND tool_name = 'read_file' AND status = 'completed' " +
        "AND output_text LIKE '%sha256=%'")
    $durableProgressMigrationsAfter = Get-AcceptanceSqlScalar -Sql (
        "SELECT COUNT(*) FROM t_agent_run_event WHERE task_id = $durableProgressTaskId " +
        "AND event_type = 'RUN_PROGRESS_MIGRATED'")
    if ($durableProgressEpochAfter -le $durableProgressEpochBefore -or $durableReadParts -ne 1 -or
        $durableProgressMigrationsAfter -ne 0 -or
        -not ([string]$durableProgressAfter.summary).Contains('Durable execution progress survived JVM restart')) {
        throw "Durable execution progress did not reconstruct from Tool Parts after restart: beforeEpoch=$durableProgressEpochBefore afterEpoch=$durableProgressEpochAfter reads=$durableReadParts migrations=$durableProgressMigrationsAfter summary=$($durableProgressAfter.summary)"
    }
    $evidence.durableExecutionProgressRestart = $true
    $evidence.durableExecutionProgressCheckpointRetired = $true
    $evidence.durableExecutionProgressEventOrder = $true
    $evidence.durableExecutionProgressTaskId = $durableProgressTaskId

    $permissionEvents = Invoke-AgentStream -Message '[acceptance:permission] restart recovery'
    $permission = Get-RequiredEvent -Events $permissionEvents -Type 'PERMISSION_ASK'
    $permissionTaskId = [long]$permission.data.taskId
    Restart-AcceptanceBackend
    Invoke-ApiData -Path "/student/projects/$projectId/agent/permission/approve" -Method POST -Body @{
        requestId = [string]$permission.data.requestId; action = 'once'; feedback = ''
    } | Out-Null
    Assert-SameTaskContinuation -TaskId $permissionTaskId -RequiredType 'PERMISSION_ASK'
    $evidence.permissionRestart = $true

    foreach ($action in @('approve','reject')) {
        $commandEvents = Invoke-AgentStream -Message '[acceptance:approval] restart recovery'
        $approval = Get-RequiredEvent -Events $commandEvents -Type 'COMMAND_APPROVAL_REQUIRED'
        $commandTaskId = [long]$approval.data.taskId
        $approvalId = [string]$approval.data.approvalId
        $commandExposure = Get-RequiredEvent -Events $commandEvents -Type 'TOOL_EXPOSURE'
        if (-not (@($commandExposure.data.definitions | Where-Object { [string]$_.name -eq 'shell' }).Count -eq 1) -or
            @($commandExposure.data.definitions | Where-Object { [string]$_.name -eq 'list_files' }).Count -ne 0) {
            throw 'Command approval scenario does not match the exposed shell tool contract.'
        }
        $beforeRestart = Invoke-ApiData -Path "/student/projects/$projectId/agent/tasks/$commandTaskId"
        if ([string]$beforeRestart.status -ne 'waiting_approval') {
            throw "Command approval task $commandTaskId was $($beforeRestart.status) before restart."
        }
        Restart-AcceptanceBackend
        $afterRestart = Invoke-ApiData -Path "/student/projects/$projectId/agent/tasks/$commandTaskId"
        if ([string]$afterRestart.status -ne 'waiting_approval') {
            throw "Command approval task $commandTaskId was $($afterRestart.status) after restart."
        }
        $decision = Invoke-ApiData -Path "/student/projects/$projectId/agent/command-approvals/$approvalId/decision" -Method POST -Body @{
            action = $action; decisionIdempotencyKey = [Guid]::NewGuid().ToString()
        }
        $afterDecision = Invoke-ApiData -Path "/student/projects/$projectId/agent/tasks/$commandTaskId"
        if ($action -eq 'approve' -and [string]$afterDecision.status -ne 'waiting_approval') {
            throw "Command approval task $commandTaskId was $($afterDecision.status) immediately after approve decision."
        }
        if ($action -eq 'approve') {
            Invoke-ApiData -Path "/student/projects/$projectId/agent/command-approvals/$approvalId/execute" -Method POST | Out-Null
        }
        Assert-SameTaskContinuation -TaskId $commandTaskId -RequiredType 'COMMAND_APPROVAL_REQUIRED'
        $taskProjection = Invoke-ApiData -Path "/student/projects/$projectId/agent/tasks/$commandTaskId"
        $toolParts = @($taskProjection.parts | Where-Object { [string]$_.partType -eq 'tool' })
        $compatibilityCalls = @($taskProjection.toolCalls)
        if ($toolParts.Count -eq 0 -or $compatibilityCalls.Count -ne $toolParts.Count) {
            throw "Tool Part authority projection count mismatch for task $commandTaskId."
        }
        foreach ($compatibilityCall in $compatibilityCalls) {
            $matchingPart = @($toolParts | Where-Object {
                [string]$_.toolCallId -eq [string]$compatibilityCall.toolCallId
            }) | Select-Object -First 1
            $missingPart = -not $matchingPart
            $statusMismatch = [string]$matchingPart.status -ne [string]$compatibilityCall.status
            $toolMismatch = [string]$matchingPart.tool -ne [string]$compatibilityCall.tool
            $detailMismatch = [string]$matchingPart.output -ne [string]$compatibilityCall.detail
            if ($missingPart -or $statusMismatch -or $toolMismatch -or $detailMismatch) {
                throw "Compatibility toolCalls diverged from durable Tool Part for task $commandTaskId."
            }
        }
        if (@($toolParts | Where-Object { [string]$_.tool -eq 'list_files' }).Count -ne 0) {
            throw "Command approval scenario invoked list_files outside its durable tool exposure for task $commandTaskId."
        }
        if ($action -eq 'approve') { $evidence.commandApproveRestart = $true } else { $evidence.commandRejectRestart = $true }
    }
    $evidence.toolPartAuthority = $true

    $approvedCancelEvents = Invoke-AgentStream -Message '[acceptance:approval-cancel] interrupt approved command'
    $approvedCancelApproval = Get-RequiredEvent -Events $approvedCancelEvents -Type 'COMMAND_APPROVAL_REQUIRED'
    $approvedCancelTaskId = [long]$approvedCancelApproval.data.taskId
    $approvedCancelApprovalId = [string]$approvedCancelApproval.data.approvalId
    $approvedCancelSessionId = [string]$approvedCancelApproval.data.sessionId
    $approvedCancelToolCallId = [string]$approvedCancelApproval.data.toolCallId
    Invoke-ApiData -Path "/student/projects/$projectId/agent/command-approvals/$approvedCancelApprovalId/decision" -Method POST -Body @{
        action = 'approve'; decisionIdempotencyKey = [Guid]::NewGuid().ToString()
    } | Out-Null
    $approvedCancelExecuteUri = "$baseUrl/student/projects/$projectId/agent/command-approvals/$approvedCancelApprovalId/execute"
    $approvedCancelJob = Start-Job -ScriptBlock {
        param($Uri, $Headers, $Timeout)
        Invoke-RestMethod -Uri $Uri -Method Post -Headers $Headers -TimeoutSec $Timeout
    } -ArgumentList $approvedCancelExecuteUri, (Get-Headers), $TimeoutSeconds
    try {
        $executionStarted = $null
        $executionDeadline = [DateTime]::UtcNow.AddSeconds(15)
        do {
            $approvedCancelDurableEvents = Get-TaskEvents -TaskId $approvedCancelTaskId
            $executionStarted = $approvedCancelDurableEvents | Where-Object { $_.type -eq 'COMMAND_EXECUTION_STARTED' } | Select-Object -First 1
            if ($executionStarted) { break }
            if ($approvedCancelJob.State -in @('Completed','Failed','Stopped')) {
                throw "Approved cancellation command ended before interrupt registration; jobState=$($approvedCancelJob.State)."
            }
            Start-Sleep -Milliseconds 100
        } while ([DateTime]::UtcNow -lt $executionDeadline)
        if (-not $executionStarted) { throw 'Approved command did not publish COMMAND_EXECUTION_STARTED in time.' }

        $approvedCancelTimer = [Diagnostics.Stopwatch]::StartNew()
        Invoke-ApiData -Path "/student/projects/$projectId/agent/interrupt" -Method POST -Body @{
            sessionId = $approvedCancelSessionId; taskId = [string]$approvedCancelTaskId
        } | Out-Null
        Wait-Job -Job $approvedCancelJob -Timeout 10 | Out-Null
        if ($approvedCancelJob.State -ne 'Completed') {
            throw "Approved command execute request did not finish after interrupt; jobState=$($approvedCancelJob.State)."
        }
        $approvedCancelResponse = Receive-Job -Job $approvedCancelJob -ErrorAction Stop
        $approvedCancelTimer.Stop()
        $approvedCancelElapsedMs = [int]$approvedCancelTimer.ElapsedMilliseconds
        if ($approvedCancelElapsedMs -ge 5000) {
            throw "Approved command cancellation took ${approvedCancelElapsedMs}ms."
        }
        if (-not $approvedCancelResponse -or [int]$approvedCancelResponse.code -ne 0 -or
            [string]$approvedCancelResponse.data.executionStatus -ne 'cancelled' -or
            [string]$approvedCancelResponse.data.status -ne 'cancelled') {
            throw "Approved command execute response did not report cancelled: $($approvedCancelResponse | ConvertTo-Json -Compress -Depth 8)"
        }

        $approvedCancelledTask = Wait-TaskTerminal -TaskId $approvedCancelTaskId -Seconds 15
        if ([string]$approvedCancelledTask.status -ne 'cancelled') {
            throw "Approved command task ended as $($approvedCancelledTask.status), not cancelled."
        }
        $approvedCancelToolParts = @($approvedCancelledTask.parts | Where-Object {
            [string]$_.toolCallId -eq $approvedCancelToolCallId -and [string]$_.partType -eq 'tool'
        })
        if ($approvedCancelToolParts.Count -ne 1 -or [string]$approvedCancelToolParts[0].status -ne 'interrupted') {
            throw 'Approved command compatibility Tool Part was not terminalized as interrupted.'
        }
        $approvedCancelProviderCalls = @($approvedCancelledTask.parts | Where-Object {
            [string]$_.toolCallId -eq $approvedCancelToolCallId -and [string]$_.partType -eq 'tool_call'
        })
        if ($approvedCancelProviderCalls.Count -eq 0 -or
            @($approvedCancelProviderCalls | Where-Object { [string]$_.status -ne 'interrupted' }).Count -gt 0) {
            throw 'Approved command Provider tool_call Part was not terminalized as interrupted.'
        }
        $approvedCancelToolResults = @($approvedCancelledTask.parts | Where-Object {
            [string]$_.toolCallId -eq $approvedCancelToolCallId -and [string]$_.partType -eq 'tool_result'
        })
        if ($approvedCancelToolResults.Count -ne 1 -or
            [string]$approvedCancelToolResults[0].output -notmatch 'status=interrupted') {
            throw 'Approved command cancellation did not persist a protocol-safe interrupted tool result.'
        }
        $approvedCancelDurableEvents = Get-TaskEvents -TaskId $approvedCancelTaskId
        if (@($approvedCancelDurableEvents | Where-Object { $_.type -eq 'COMMAND_EXECUTION_CANCELLED' }).Count -ne 1 -or
            @($approvedCancelDurableEvents | Where-Object { $_.type -eq 'RUN_CANCELLATION_REQUESTED' }).Count -ne 1 -or
            @($approvedCancelDurableEvents | Where-Object { $_.type -eq 'RUN_CANCELLED' }).Count -ne 1) {
            throw 'Approved command cancellation did not persist one command, request, and terminal cancellation event.'
        }
        $evidence.approvedCommandCancellation = $true
        $evidence.approvedCommandCancellationElapsedMs = $approvedCancelElapsedMs
    } finally {
        Remove-Job -Job $approvedCancelJob -Force -ErrorAction SilentlyContinue
    }

    # Crash the backend after the real approved process identity is durable, then prove startup recovery reaps it and resumes without replay.
    $approvedRestartEvents = Invoke-AgentStream -Message '[acceptance:approval-cancel] restart approved command recovery'
    $approvedRestartApproval = Get-RequiredEvent -Events $approvedRestartEvents -Type 'COMMAND_APPROVAL_REQUIRED'
    $approvedRestartTaskId = [long]$approvedRestartApproval.data.taskId
    $approvedRestartApprovalId = [string]$approvedRestartApproval.data.approvalId
    $approvedRestartToolCallId = [string]$approvedRestartApproval.data.toolCallId
    Invoke-ApiData -Path "/student/projects/$projectId/agent/command-approvals/$approvedRestartApprovalId/decision" -Method POST -Body @{
        action = 'approve'; decisionIdempotencyKey = [Guid]::NewGuid().ToString()
    } | Out-Null
    $approvedRestartExecuteUri = "$baseUrl/student/projects/$projectId/agent/command-approvals/$approvedRestartApprovalId/execute"
    $approvedRestartJob = Start-Job -ScriptBlock {
        param($Uri, $Headers, $Timeout)
        Invoke-RestMethod -Uri $Uri -Method Post -Headers $Headers -TimeoutSec $Timeout
    } -ArgumentList $approvedRestartExecuteUri, (Get-Headers), $TimeoutSeconds
    $approvedRestartBackendStopped = $false
    try {
        $processBound = $null
        $processBoundDeadline = [DateTime]::UtcNow.AddSeconds(15)
        do {
            $approvedRestartDurableEvents = Get-TaskEvents -TaskId $approvedRestartTaskId
            $processBound = $approvedRestartDurableEvents |
                Where-Object { $_.type -eq 'COMMAND_EXECUTION_PROCESS_BOUND' } | Select-Object -First 1
            if ($processBound) { break }
            if ($approvedRestartJob.State -in @('Completed','Failed','Stopped')) {
                throw "Approved restart command ended before process identity became durable; jobState=$($approvedRestartJob.State)."
            }
            Start-Sleep -Milliseconds 100
        } while ([DateTime]::UtcNow -lt $processBoundDeadline)
        if (-not $processBound) { throw 'Approved restart command did not persist COMMAND_EXECUTION_PROCESS_BOUND in time.' }

        $processSql = "SELECT process_id FROM t_command_audit_event WHERE approval_id = '$approvedRestartApprovalId' AND event_type = 'EXECUTION_PROCESS_BOUND' ORDER BY event_id DESC LIMIT 1"
        $processSqlText = (Invoke-AcceptanceSql -Sql $processSql) -join "`n"
        $processIdMatches = [regex]::Matches($processSqlText, '(?m)^\s*(\d+)\s*$')
        if ($processIdMatches.Count -lt 1) {
            throw "Durable process identity query returned no PID: $processSqlText"
        }
        $approvedRestartProcessId = [long]$processIdMatches[$processIdMatches.Count - 1].Groups[1].Value
        if (-not (Test-ProcessAlive -ProcessId $approvedRestartProcessId)) {
            throw "Approved restart process $approvedRestartProcessId was not alive before backend crash."
        }

        Stop-AcceptanceBackend
        $approvedRestartBackendStopped = $true
        Start-Sleep -Milliseconds 500
        if (-not (Test-ProcessAlive -ProcessId $approvedRestartProcessId)) {
            throw "Approved restart process $approvedRestartProcessId did not survive the forced backend crash; orphan recovery was not exercised."
        }

        # 用数据库时钟固定租约仍有效，避免把 JVM 启动速度误当成恢复语义。
        Invoke-AcceptanceSql -Sql (
            "UPDATE t_agent_task SET execution_lease_expires_at = DATEADD('SECOND', 120, CURRENT_TIMESTAMP), " +
            "execution_heartbeat_at = CURRENT_TIMESTAMP WHERE task_id = $approvedRestartTaskId") | Out-Null
        $futureLeaseRows = Get-AcceptanceSqlScalar -Sql (
            "SELECT COUNT(*) FROM t_agent_task WHERE task_id = $approvedRestartTaskId " +
            "AND execution_lease_expires_at > CURRENT_TIMESTAMP")
        if ($futureLeaseRows -ne 1) {
            throw "Unable to establish a deterministic active execution lease for task $approvedRestartTaskId."
        }

        Start-AcceptanceBackend -Profile 'acceptance,local'
        $approvedRestartBackendStopped = $false
        $activeLeaseDeadline = [DateTime]::UtcNow.AddSeconds(10)
        $activeLeaseEvents = @()
        do {
            if (-not (Test-ProcessAlive -ProcessId $approvedRestartProcessId)) {
                throw "Startup recovery ignored the explicitly active execution lease for process $approvedRestartProcessId."
            }
            $activeLeaseEvents = Get-TaskEvents -TaskId $approvedRestartTaskId
            if (@($activeLeaseEvents | Where-Object { $_.type -eq 'RUN_RECOVERY_ACTIVE_LEASE' }).Count -eq 1) { break }
            Start-Sleep -Milliseconds 100
        } while ([DateTime]::UtcNow -lt $activeLeaseDeadline)
        if (@($activeLeaseEvents | Where-Object { $_.type -eq 'RUN_RECOVERY_ACTIVE_LEASE' }).Count -ne 1) {
            throw 'Immediate restart did not persist the active-lease recovery fence.'
        }

        # 再显式过期同一租约，验证 durable poller 回收孤儿进程，而不是依赖等待 15 秒。
        $expireLeaseOutput = (Invoke-AcceptanceSql -Sql (
            "UPDATE t_agent_task SET execution_lease_expires_at = DATEADD('SECOND', -1, CURRENT_TIMESTAMP) " +
            "WHERE task_id = $approvedRestartTaskId")) -join "`n"
        if ($expireLeaseOutput -notmatch '(?i)Update count:\s*1') {
            throw "Unable to deterministically expire execution lease for task ${approvedRestartTaskId}: $expireLeaseOutput"
        }

        $processExitDeadline = [DateTime]::UtcNow.AddSeconds(25)
        while ((Test-ProcessAlive -ProcessId $approvedRestartProcessId) -and
               [DateTime]::UtcNow -lt $processExitDeadline) {
            Start-Sleep -Milliseconds 100
        }
        if (Test-ProcessAlive -ProcessId $approvedRestartProcessId) {
            throw "Expired-lease recovery did not terminate orphan process $approvedRestartProcessId."
        }

        $approvedRestartTask = Wait-TaskTerminal -TaskId $approvedRestartTaskId -Seconds 30
        if ([string]$approvedRestartTask.status -ne 'completed') {
            throw "Restart-recovered approved command task ended as $($approvedRestartTask.status), not completed."
        }
        $approvedRestartToolResults = @($approvedRestartTask.parts | Where-Object {
            [string]$_.toolCallId -eq $approvedRestartToolCallId -and [string]$_.partType -eq 'tool_result'
        })
        if ($approvedRestartToolResults.Count -ne 1 -or
            [string]$approvedRestartToolResults[0].output -notmatch 'outcome_lost_after_restart' -or
            [string]$approvedRestartToolResults[0].output -notmatch 'automatic_replay=false') {
            throw 'Restart recovery did not persist one protocol-safe interrupted tool result.'
        }
        $approvedRestartDurableEvents = Get-TaskEvents -TaskId $approvedRestartTaskId
        if (@($approvedRestartDurableEvents | Where-Object { $_.type -eq 'COMMAND_EXECUTION_PROCESS_BOUND' }).Count -ne 1 -or
            @($approvedRestartDurableEvents | Where-Object { $_.type -eq 'COMMAND_EXECUTION_RECOVERY_INTERRUPTED' }).Count -ne 1) {
            throw 'Restart recovery did not persist exactly one process-bound and one recovery-interrupted event.'
        }
        $evidence.approvedCommandRestartRecovery = $true
        $evidence.approvedCommandRestartProcessId = $approvedRestartProcessId
    } finally {
        Remove-Job -Job $approvedRestartJob -Force -ErrorAction SilentlyContinue
        if ($approvedRestartBackendStopped) {
            Start-AcceptanceBackend -Profile 'acceptance,local'
        }
    }

    $holderSessionId = [Guid]::NewGuid().ToString()
    $jobPayload = @{
        sessionId = $holderSessionId; conversationId = ''; mode = 'build'
        message = '[acceptance:checkout-hold] hold checkout'; activePath = ''; modelConfigId = $configId; backgroundRun = $false
    } | ConvertTo-Json -Compress
    $jobHeaders = Get-Headers
    $jobUri = "$baseUrl/student/projects/$projectId/agent/stream"
    $holder = Start-Job -ScriptBlock {
        param($Uri, $Headers, $Body, $Timeout)
        Invoke-WebRequest -UseBasicParsing -Uri $Uri -Method Post -Headers $Headers -ContentType 'application/json' -Body $Body -TimeoutSec $Timeout | Select-Object -ExpandProperty Content
    } -ArgumentList $jobUri, $jobHeaders, $jobPayload, $TimeoutSeconds
    try {
        $holderTask = Wait-TaskBySession -SessionId $holderSessionId -Statuses @('preparing', 'running') -Seconds 30
        if ([string]$holderTask.status -notin @('preparing', 'running')) {
            throw "Checkout holder was not active: $($holderTask.status)"
        }
        $contenderEvents = Invoke-AgentStream -Message '[acceptance:isolation:contender] checkout contention'
        $contenderWaiting = Get-RequiredEvent -Events $contenderEvents -Type 'WORKSPACE_WAITING'
        $contenderTaskId = [long]$contenderWaiting.data.taskId
        $contenderTaskRow = @(Invoke-ApiData -Path "/student/projects/$projectId/agent/tasks") |
            Where-Object { [long]$_.taskId -eq $contenderTaskId } | Select-Object -First 1
        if (-not $contenderTaskRow -or [string]::IsNullOrWhiteSpace([string]$contenderTaskRow.conversationId)) {
            throw 'Checkout contender did not expose durable conversation ownership.'
        }
        $encodedConversation = [Uri]::EscapeDataString([string]$contenderTaskRow.conversationId)
        $activeProjection = Invoke-ApiData -Path "/student/projects/$projectId/agent/conversations/$encodedConversation/active-task"
        if (-not $activeProjection -or [long]$activeProjection.taskId -ne $contenderTaskId) {
            throw 'Active-task projection did not return the waiting checkout task.'
        }
        $missingRunSession = -not $activeProjection.runSession
        $wrongConversation = [string]$activeProjection.runSession.conversationId -ne [string]$contenderTaskRow.conversationId
        $wrongExecutionSession = [string]$activeProjection.runSession.executionSessionId -ne [string]$contenderTaskRow.sessionId
        if ($missingRunSession -or $wrongConversation -or $wrongExecutionSession) {
            throw 'RunSession projection lost conversation/session identity.'
        }
        if (@($activeProjection.runMessages).Count -eq 0 -or @($activeProjection.parts).Count -eq 0) {
            throw 'RunMessage/RunPart projection was empty for a durable waiting task.'
        }
        $partWithoutMessage = @($activeProjection.parts) | Where-Object { -not $_.messageId } | Select-Object -First 1
        if ($partWithoutMessage) { throw 'A projected RunPart was not attached to a RunMessage.' }
        $evidence.checkoutContention = $true
        $evidence.runMessagePartProjection = $true
    } finally {
        Wait-Job -Job $holder -Timeout $TimeoutSeconds | Out-Null
        Receive-Job -Job $holder -ErrorAction SilentlyContinue | Out-Null
        Remove-Job -Job $holder -Force -ErrorAction SilentlyContinue
    }
    $contenderTask = Wait-TaskTerminal -TaskId $contenderTaskId
    if ($contenderTask.status -notin @('completed', 'failed', 'cancelled')) {
        throw "Checkout contender did not reach a terminal state: $($contenderTask.status)"
    }

    $cancelSessionId = [Guid]::NewGuid().ToString()
    $cancelPayload = @{
        sessionId = $cancelSessionId; conversationId = ''; mode = 'build'
        message = '[acceptance:checkout-hold] cancel active run'; activePath = ''; modelConfigId = $configId; backgroundRun = $false
    } | ConvertTo-Json -Compress
    $cancelJob = Start-Job -ScriptBlock {
        param($Uri, $Headers, $Body, $Timeout)
        Invoke-WebRequest -UseBasicParsing -Uri $Uri -Method Post -Headers $Headers -ContentType 'application/json' -Body $Body -TimeoutSec $Timeout | Select-Object -ExpandProperty Content
    } -ArgumentList $jobUri, $jobHeaders, $cancelPayload, $TimeoutSeconds
    try {
        $cancelTask = Wait-TaskBySession -SessionId $cancelSessionId -Statuses @('preparing', 'running') -Seconds 30
        $cancelTaskId = [long]$cancelTask.taskId
        Invoke-ApiData -Path "/student/projects/$projectId/agent/interrupt" -Method POST -Body @{
            sessionId = $cancelSessionId; taskId = [string]$cancelTaskId
        } | Out-Null
        Wait-Job -Job $cancelJob -Timeout $TimeoutSeconds | Out-Null
        $cancelContent = ((Receive-Job -Job $cancelJob -ErrorAction Stop | ForEach-Object { [string]$_ }) -join "`n")
        $cancelEvents = ConvertFrom-AgentSse -Text $cancelContent
        $directCancelled = $cancelEvents | Where-Object { $_.type -eq 'RUN_CANCELLED' } | Select-Object -First 1
        if (-not $directCancelled -or -not $directCancelled.eventId -or
            -not $directCancelled.data.PSObject.Properties['transition']) {
            throw 'Direct cancellation stream did not project the authoritative persisted RUN_CANCELLED event.'
        }
        $cancelledTask = Wait-TaskTerminal -TaskId $cancelTaskId
        if ([string]$cancelledTask.status -ne 'cancelled') { throw "Cancelled task status is $($cancelledTask.status)." }
        $durableCancelEvents = Get-TaskEvents -TaskId $cancelTaskId
        $requestedCancellation = @($durableCancelEvents | Where-Object { $_.type -eq 'RUN_CANCELLATION_REQUESTED' })
        $durableCancelled = @($durableCancelEvents | Where-Object { $_.type -eq 'RUN_CANCELLED' })
        if ($requestedCancellation.Count -ne 1 -or $durableCancelled.Count -ne 1) {
            throw "Cancellation event count mismatch: requested=$($requestedCancellation.Count), cancelled=$($durableCancelled.Count)."
        }
        if ([string]$directCancelled.eventId -ne [string]$durableCancelled[0].eventId) {
            throw 'Direct and durable cancellation events use different sequence IDs.'
        }
        $directTypes = @($cancelEvents | ForEach-Object { [string]$_.type })
        $cancelledIndex = [array]::IndexOf($directTypes, 'RUN_CANCELLED')
        $interruptedIndex = [array]::IndexOf($directTypes, 'INTERRUPTED')
        $finalIndex = [array]::IndexOf($directTypes, 'FINAL')
        $followingTerminalIndexes = @($interruptedIndex, $finalIndex) | Where-Object { $_ -ge 0 }
        if ($cancelledIndex -lt 0 -or ($followingTerminalIndexes.Count -gt 0 -and
            $cancelledIndex -ge ($followingTerminalIndexes | Measure-Object -Minimum).Minimum)) {
            throw "RUN_CANCELLED was not projected before INTERRUPTED/FINAL: $($directTypes -join ',')."
        }
        if ([long]$requestedCancellation[0].eventId -ge [long]$durableCancelled[0].eventId) {
            throw 'RUN_CANCELLATION_REQUESTED was not persisted before RUN_CANCELLED.'
        }
        $cancelTransition = $durableCancelled[0].data.transition
        if (-not $cancelTransition -or $cancelTransition.previousState -ne 'cancelling' -or
            $cancelTransition.nextState -ne 'cancelled' -or $cancelTransition.actor -ne 'agent_run_lifecycle') {
            throw "Cancelled state event is missing canonical transition audit: $($durableCancelled[0].data | ConvertTo-Json -Compress -Depth 8)"
        }
        Invoke-ApiData -Path "/student/projects/$projectId/agent/interrupt" -Method POST -Body @{
            sessionId = $cancelSessionId; taskId = [string]$cancelTaskId
        } | Out-Null
        $eventsAfterDuplicateCancel = Get-TaskEvents -TaskId $cancelTaskId
        if (@($eventsAfterDuplicateCancel | Where-Object { $_.type -eq 'RUN_CANCELLATION_REQUESTED' }).Count -ne 1 -or
            @($eventsAfterDuplicateCancel | Where-Object { $_.type -eq 'RUN_CANCELLED' }).Count -ne 1) {
            throw 'A duplicate cancellation request created additional durable cancellation events.'
        }
        $evidence.authoritativeCancellationProjection = $true
    } finally {
        Remove-Job -Job $cancelJob -Force -ErrorAction SilentlyContinue
    }

    $retryStreamEvents = Invoke-AgentStream -Message '[acceptance:stream-break]'
    $directRetryScheduled = $retryStreamEvents | Where-Object { $_.type -eq 'RUN_MODEL_RETRY_SCHEDULED' } | Select-Object -First 1
    if (-not $directRetryScheduled -or -not $directRetryScheduled.eventId) {
        throw 'Direct model stream did not project the authoritative persisted RUN_MODEL_RETRY_SCHEDULED event.'
    }
    $retryTaskId = [long](($retryStreamEvents | Where-Object { $_.data.taskId } | Select-Object -First 1).data.taskId)
    $retryTerminalTask = Wait-TaskTerminal -TaskId $retryTaskId -Seconds 60
    if ([string]$retryTerminalTask.status -ne 'failed') {
        throw "Recoverable stream interruption ended as $($retryTerminalTask.status), expected failed after bounded retries."
    }
    $durableRetryEvents = Get-TaskEvents -TaskId $retryTaskId
    $scheduledRetries = @($durableRetryEvents | Where-Object { $_.type -eq 'RUN_MODEL_RETRY_SCHEDULED' })
    $startedRetries = @($durableRetryEvents | Where-Object { $_.type -eq 'RUN_MODEL_RETRY_STARTED' })
    $legacyRetryEvents = @($durableRetryEvents | Where-Object { $_.type -eq 'RETRY_SCHEDULED' })
    if ($scheduledRetries.Count -ne 2 -or $startedRetries.Count -ne 2) {
        throw "Bounded retry event count mismatch: scheduled=$($scheduledRetries.Count), started=$($startedRetries.Count)."
    }
    if ($legacyRetryEvents.Count -ne 0) {
        throw "Legacy RETRY_SCHEDULED events remain durable: $($legacyRetryEvents.Count)."
    }
    if ([string]$directRetryScheduled.eventId -ne [string]$scheduledRetries[0].eventId) {
        throw 'Direct and durable model retry events use different sequence IDs.'
    }
    $retryTransition = $scheduledRetries[0].data.transition
    if (-not $retryTransition -or $retryTransition.previousState -ne 'running' -or
        $retryTransition.nextState -ne 'retrying' -or $retryTransition.actor -ne 'agent_run_lifecycle') {
        throw "Model retry event is missing canonical transition audit: $($scheduledRetries[0].data | ConvertTo-Json -Compress -Depth 8)"
    }
    $retryTaskMatches = @(Invoke-ApiData -Path "/student/projects/$projectId/agent/tasks" |
        Where-Object { [string]$_.sessionId -eq [string]$retryTerminalTask.sessionId })
    if ($retryTaskMatches.Count -ne 1 -or [long]$retryTaskMatches[0].taskId -ne $retryTaskId) {
        throw 'Model retry created a second task instead of resuming the original task/epoch.'
    }
    $evidence.authoritativeModelRetryProjection = $true

    $compactionConfig = Invoke-ApiData -Path '/student/model-configs' -Method POST -Body @{
        configName = 'Acceptance Compaction Restart'; provider = 'acceptance_scripted'; modelName = 'acceptance-compaction-restart'
        apiKey = 'acceptance-placeholder-not-a-secret'; baseUrl = 'acceptance://scripted'; maxTokens = 4096; contextWindowTokens = 32768
        temperature = 0.0; isDefault = $false; promptCacheKeyEnabled = $false
        reasoningEffort = 'medium'; imageInputEnabled = $false
        compactionAuto = $true; compactionPrune = $false; compactionTailTurns = 1
        compactionPreserveRecentTokens = 8000; compactionReservedTokens = 4096; compactionThresholdPercent = 70
    }
    $compactionConfigId = [int]$compactionConfig.configId
    $configId = $compactionConfigId
    $compactionCancelEvents = Invoke-AgentStream -Message '[acceptance:compaction] [acceptance:compaction-cancel] cancel active compaction'
    $compactionCancelQuestion = Get-RequiredEvent -Events $compactionCancelEvents -Type 'USER_QUESTION'
    $compactionCancelTaskId = [long]$compactionCancelQuestion.data.taskId
    $compactionCancelRequestId = [string]$compactionCancelQuestion.data.requestId
    $compactionCancelExposure = Get-RequiredEvent -Events $compactionCancelEvents -Type 'TOOL_EXPOSURE'
    if (-not (@($compactionCancelExposure.data.definitions | Where-Object { [string]$_.name -eq 'glob' }).Count -eq 1) -or
        @($compactionCancelExposure.data.definitions | Where-Object { [string]$_.name -eq 'list_files' }).Count -ne 0) {
        throw 'Compaction cancellation scenario does not match the exposed glob tool contract.'
    }
    Invoke-ApiData -Path "/student/projects/$projectId/agent/question/reply" -Method POST -Body @{
        requestId = $compactionCancelRequestId; action = 'answer'; answer = 'continue then cancel compaction'
    } | Out-Null
    $runningCompaction = Wait-TaskCompactionState -TaskId $compactionCancelTaskId -Status 'running' -Seconds 60
    if ([string]$runningCompaction.task.status -notin @('running', 'preparing')) {
        throw "Compaction cancellation task was not active while its compaction was running: $($runningCompaction.task.status)"
    }
    $completedLargeGlob = Get-AcceptanceSqlScalar -Sql (
        "SELECT COUNT(*) FROM t_agent_run_part WHERE task_id = $compactionCancelTaskId " +
        "AND part_type = 'tool' AND tool_name = 'glob' AND status = 'completed' " +
        "AND tool_call_id = 'acceptance-compaction-large-tool-call'")
    if ($completedLargeGlob -ne 1) {
        throw 'Compaction cancellation did not follow the completed large exposed glob call.'
    }
    $compactionCancelTimer = [Diagnostics.Stopwatch]::StartNew()
    Invoke-ApiData -Path "/student/projects/$projectId/agent/interrupt" -Method POST -Body @{
        sessionId = [string]$runningCompaction.task.sessionId; taskId = [string]$compactionCancelTaskId
    } | Out-Null
    $compactionCancelledTask = Wait-TaskTerminal -TaskId $compactionCancelTaskId -Seconds 60
    $compactionCancelTimer.Stop()
    $compactionCancellationElapsedMs = [int]$compactionCancelTimer.ElapsedMilliseconds
    if ($compactionCancellationElapsedMs -ge 5000) {
        throw "Compaction cancellation took ${compactionCancellationElapsedMs}ms despite a cancellation-aware Provider contract."
    }
    if ([string]$compactionCancelledTask.status -ne 'cancelled') {
        throw "Compaction cancellation task ended as $($compactionCancelledTask.status), expected cancelled."
    }
    $cancelledCompactions = @($compactionCancelledTask.compactions | Where-Object {
        [string]$_.status -eq 'failed' -and [string]$_.failureReason -eq 'Compaction cancelled'
    })
    $runningAfterCancel = @($compactionCancelledTask.compactions | Where-Object { [string]$_.status -eq 'running' })
    $completedAfterCancel = @($compactionCancelledTask.compactions | Where-Object { [string]$_.status -eq 'completed' })
    if ($cancelledCompactions.Count -ne 1 -or $runningAfterCancel.Count -ne 0 -or $completedAfterCancel.Count -ne 0) {
        throw "Compaction cancellation terminal mismatch: $($compactionCancelledTask.compactions | ConvertTo-Json -Compress -Depth 8)"
    }
    $compactionCancelDurableEvents = Get-TaskEvents -TaskId $compactionCancelTaskId
    if (@($compactionCancelDurableEvents | Where-Object { $_.type -eq 'COMPACTION_FAILED' }).Count -ne 1 -or
        @($compactionCancelDurableEvents | Where-Object { $_.type -eq 'COMPACTION_COMPLETED' }).Count -ne 0 -or
        @($compactionCancelDurableEvents | Where-Object { $_.type -eq 'RUN_CANCELLED' }).Count -ne 1) {
        throw 'Compaction cancellation did not persist one failed projection, zero completed projections, and one task cancellation.'
    }
    $evidence.compactionCancellationTerminal = $true
    $evidence.compactionCancellationElapsedMs = $compactionCancellationElapsedMs

    $compactionRestartEvents = Invoke-AgentStream -Message '[acceptance:compaction] [acceptance:compaction-restart] durable epoch restart recovery'
    $firstCompactionQuestion = Get-RequiredEvent -Events $compactionRestartEvents -Type 'USER_QUESTION'
    $compactionTaskId = [long]$firstCompactionQuestion.data.taskId
    $firstCompactionRequestId = [string]$firstCompactionQuestion.data.requestId
    $legacyCheckpointTask = Invoke-ApiData -Path "/student/projects/$projectId/agent/tasks/$compactionTaskId"
    $legacyCheckpointConversationId = [string]$legacyCheckpointTask.conversationId
    $projectWorkspacePath = [string]$project.workspacePath
    if ([string]::IsNullOrWhiteSpace($projectWorkspacePath)) {
        $projectWorkspacePath = [string](Invoke-ApiData -Path "/student/projects/$projectId").workspacePath
    }
    if ([string]::IsNullOrWhiteSpace($projectWorkspacePath) -or -not (Test-Path -LiteralPath $projectWorkspacePath -PathType Container)) {
        throw "Acceptance project workspace path is unavailable: $projectWorkspacePath"
    }
    $checkpointSegment = ConvertTo-LegacyCheckpointSegment -Value $legacyCheckpointConversationId
    $legacyCheckpointDirectory = Join-Path $projectWorkspacePath ".labex\agent-checkpoints\$checkpointSegment"
    New-Item -ItemType Directory -Force -Path $legacyCheckpointDirectory | Out-Null
    $legacyCheckpointPath = Join-Path $legacyCheckpointDirectory "$compactionTaskId.json"
    $legacyCheckpointPayload = [ordered]@{
        version = 2
        conversationId = $legacyCheckpointConversationId
        taskId = $compactionTaskId
        status = 'waiting_user'
        stage = 'intake'
    } | ConvertTo-Json -Compress
    [IO.File]::WriteAllText($legacyCheckpointPath, $legacyCheckpointPayload, [Text.UTF8Encoding]::new($false))
    $legacyCheckpointHitBefore = Get-AcceptanceSqlScalar -Sql (
        "SELECT COALESCE((SELECT read_hit_count FROM t_agent_legacy_migration_gate " +
        "WHERE reader_key = 'legacy_checkpoint'), 0)")
    $legacyCheckpointMarkerBefore = Get-AcceptanceSqlScalar -Sql (
        "SELECT COUNT(*) FROM t_agent_run_event WHERE task_id = $compactionTaskId " +
        "AND event_type = 'LEGACY_CHECKPOINT_INSPECTED'")
    if ($legacyCheckpointHitBefore -ne 0 -or $legacyCheckpointMarkerBefore -ne 0) {
        throw "Legacy checkpoint acceptance source was already inspected: hits=$legacyCheckpointHitBefore marker=$legacyCheckpointMarkerBefore"
    }

    Invoke-ApiData -Path "/student/projects/$projectId/agent/question/reply" -Method POST -Body @{
        requestId = $firstCompactionRequestId; action = 'answer'; answer = 'continue compaction acceptance'
    } | Out-Null
    $checkpointWait = Wait-TaskPendingInteraction -TaskId $compactionTaskId -PreviousRequestId $firstCompactionRequestId -Seconds 90
    $completedCompactions = @($checkpointWait.compactions | Where-Object { [string]$_.status -eq 'completed' } |
        Sort-Object { [long]$_.compactionEpoch })
    if ($completedCompactions.Count -eq 0) {
        throw "Task $compactionTaskId reached the restart checkpoint without a completed durable compaction."
    }
    $legacyCheckpointHitAfterFirstResume = Get-AcceptanceSqlScalar -Sql (
        "SELECT read_hit_count FROM t_agent_legacy_migration_gate WHERE reader_key = 'legacy_checkpoint'")
    $legacyCheckpointSourceHitsAfterFirstResume = Get-AcceptanceSqlScalar -Sql (
        "SELECT source_item_hit_count FROM t_agent_legacy_migration_gate WHERE reader_key = 'legacy_checkpoint'")
    $legacyCheckpointMarkerAfterFirstResume = Get-AcceptanceSqlScalar -Sql (
        "SELECT COUNT(*) FROM t_agent_run_event WHERE task_id = $compactionTaskId " +
        "AND event_type = 'LEGACY_CHECKPOINT_INSPECTED' " +
        "AND idempotency_key = 'legacy-checkpoint-inspected:$compactionTaskId'")
    if ($legacyCheckpointHitAfterFirstResume -ne 1 -or
        $legacyCheckpointSourceHitsAfterFirstResume -ne 1 -or
        $legacyCheckpointMarkerAfterFirstResume -ne 1) {
        throw "First legacy checkpoint resume did not persist exactly one hit and marker: hits=$legacyCheckpointHitAfterFirstResume sourceHits=$legacyCheckpointSourceHitsAfterFirstResume marker=$legacyCheckpointMarkerAfterFirstResume"
    }
    $completedEpoch = [long]$completedCompactions[-1].compactionEpoch
    $compactionInsertSql = @"
INSERT INTO t_agent_compaction_record (
    task_id, conversation_id, student_id, project_id, execution_epoch, compaction_epoch,
    trigger_reason, status, previous_summary, summary, compacted_head, retained_tail,
    tail_start_index, retained_turns, source_max_sequence, estimated_tokens_before,
    estimated_tokens_after, model_window_tokens, reserved_output_tokens, failure_reason,
    create_time, update_time
)
SELECT task_id, conversation_id, student_id, project_id, execution_epoch, compaction_epoch + 1,
       'acceptance_restart_fault', 'running', previous_summary, NULL, compacted_head, retained_tail,
       tail_start_index, retained_turns, source_max_sequence, estimated_tokens_before,
       NULL, model_window_tokens, reserved_output_tokens, NULL, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP
FROM t_agent_compaction_record
WHERE compaction_id = (
    SELECT MAX(compaction_id) FROM t_agent_compaction_record
    WHERE task_id = $compactionTaskId AND status = 'completed'
);
"@
    Invoke-AcceptanceSql -Sql $compactionInsertSql | Out-Null
    $beforeCompactionRestart = Invoke-ApiData -Path "/student/projects/$projectId/agent/tasks/$compactionTaskId"
    $syntheticRunning = @($beforeCompactionRestart.compactions | Where-Object {
        [string]$_.triggerReason -eq 'acceptance_restart_fault' -and [string]$_.status -eq 'running'
    })
    if ($syntheticRunning.Count -ne 1 -or [long]$syntheticRunning[0].compactionEpoch -ne ($completedEpoch + 1)) {
        throw "Synthetic running compaction was not persisted at epoch $($completedEpoch + 1)."
    }

    Restart-AcceptanceBackend
    $afterCompactionRestart = Invoke-ApiData -Path "/student/projects/$projectId/agent/tasks/$compactionTaskId"
    if ([string]$afterCompactionRestart.status -ne 'waiting_user') {
        throw "Compaction checkpoint task $compactionTaskId was $($afterCompactionRestart.status) after restart."
    }
    $syntheticFailed = @($afterCompactionRestart.compactions | Where-Object {
        [string]$_.triggerReason -eq 'acceptance_restart_fault'
    })
    if ($syntheticFailed.Count -ne 1 -or [string]$syntheticFailed[0].status -ne 'failed' -or
        [string]$syntheticFailed[0].failureReason -notlike '*without the original compaction execution lease*') {
        throw "Interrupted compaction epoch was not closed by startup recovery: $($syntheticFailed | ConvertTo-Json -Compress -Depth 5)"
    }
    $preservedCompleted = @($afterCompactionRestart.compactions | Where-Object {
        [string]$_.status -eq 'completed' -and [long]$_.compactionEpoch -eq $completedEpoch
    })
    if ($preservedCompleted.Count -ne 1) {
        throw "Startup recovery did not preserve completed compaction epoch $completedEpoch."
    }
    $secondCompactionRequestId = [string]$afterCompactionRestart.pendingInteraction.requestId
    if ([string]::IsNullOrWhiteSpace($secondCompactionRequestId) -or $secondCompactionRequestId -eq $firstCompactionRequestId) {
        throw 'Restart checkpoint did not expose the second durable question interaction.'
    }
    Invoke-ApiData -Path "/student/projects/$projectId/agent/question/reply" -Method POST -Body @{
        requestId = $secondCompactionRequestId; action = 'answer'; answer = 'continue after restart'
    } | Out-Null
    Assert-SameTaskContinuation -TaskId $compactionTaskId -RequiredType 'COMPACTION_COMPLETED'
    $completedAfterResume = @(($(Invoke-ApiData -Path "/student/projects/$projectId/agent/tasks/$compactionTaskId").compactions) |
        Where-Object { [string]$_.status -eq 'completed' } | Sort-Object { [long]$_.compactionEpoch })
    if ($completedAfterResume.Count -eq 0 -or [long]$completedAfterResume[-1].compactionEpoch -ne $completedEpoch) {
        throw 'Interaction resume did not continue from the previously completed compaction epoch.'
    }
    $legacyCheckpointHitAfterSecondResume = Get-AcceptanceSqlScalar -Sql (
        "SELECT read_hit_count FROM t_agent_legacy_migration_gate WHERE reader_key = 'legacy_checkpoint'")
    $legacyCheckpointMarkerAfterSecondResume = Get-AcceptanceSqlScalar -Sql (
        "SELECT COUNT(*) FROM t_agent_run_event WHERE task_id = $compactionTaskId " +
        "AND event_type = 'LEGACY_CHECKPOINT_INSPECTED'")
    if ($legacyCheckpointHitAfterSecondResume -ne $legacyCheckpointHitAfterFirstResume -or
        $legacyCheckpointMarkerAfterSecondResume -ne 1) {
        throw "Repeated resume re-read the legacy checkpoint or duplicated its marker: firstHits=$legacyCheckpointHitAfterFirstResume secondHits=$legacyCheckpointHitAfterSecondResume marker=$legacyCheckpointMarkerAfterSecondResume"
    }
    $evidence.legacyCheckpointInspectionRestart = $true
    $evidence.legacyCheckpointInspectionTaskId = $compactionTaskId
    $evidence.compactionEpochRecovery = $true
    Invoke-ApiData -Path "/student/model-configs/$compactionConfigId" -Method DELETE | Out-Null
    $compactionConfigId = $null
    $configId = $originalConfigId

    $seedEvents = Invoke-AgentStream -Message '[acceptance:isolation:compaction-seed-1]'
    $seedDone = Get-RequiredEvent -Events $seedEvents -Type 'DONE'
    $seedTaskId = [long](($seedEvents | Where-Object { $_.data.taskId } | Select-Object -First 1).data.taskId)
    $seedTask = Wait-TaskTerminal -TaskId $seedTaskId
    $conversationId = [string]$seedTask.conversationId
    $secondSeedEvents = Invoke-AgentStream -Message '[acceptance:isolation:compaction-seed-2]' -ConversationId $conversationId
    $secondSeedDone = Get-RequiredEvent -Events $secondSeedEvents -Type 'DONE'
    $secondSeedTaskId = [long](($secondSeedEvents | Where-Object { $_.data.taskId } | Select-Object -First 1).data.taskId)
    $secondSeedTask = Wait-TaskTerminal -TaskId $secondSeedTaskId
    $thirdSeedEvents = Invoke-AgentStream -Message '[acceptance:isolation:compaction-seed-3]' -ConversationId $conversationId
    $thirdSeedDone = Get-RequiredEvent -Events $thirdSeedEvents -Type 'DONE'
    $thirdSeedTaskId = [long](($thirdSeedEvents | Where-Object { $_.data.taskId } | Select-Object -First 1).data.taskId)
    $thirdSeedTask = Wait-TaskTerminal -TaskId $thirdSeedTaskId

    $forkConversation = Invoke-ApiData -Path "/student/projects/$projectId/agent/conversations/$conversationId/fork" -Method POST -Body @{
        taskId = $thirdSeedTaskId
    }
    $forkConversationId = [string]$forkConversation.conversationId
    if ([string]::IsNullOrWhiteSpace($forkConversationId) -or
        [long]$forkConversation.forkedFromTaskId -ne $thirdSeedTaskId -or
        [string]$forkConversation.parentConversationId -ne $conversationId) {
        throw "Fork response did not persist the requested durable boundary: $($forkConversation | ConvertTo-Json -Compress -Depth 6)"
    }
    $forkBoundaryRowCount = Get-AcceptanceSqlScalar -Sql (
        "SELECT COUNT(*) FROM t_agent_conversation WHERE conversation_id = '$forkConversationId' " +
        "AND parent_conversation_id = '$conversationId' AND forked_from_task_id = $thirdSeedTaskId")
    if ($forkBoundaryRowCount -ne 1) {
        throw 'Fork conversation row did not persist exactly one immutable parent task boundary.'
    }

    # fork 只写 immutable task boundary；不得再复制旧 UI 事件。
    $copiedForkEventCount = Get-AcceptanceSqlScalar -Sql "SELECT COUNT(*) FROM t_agent_message WHERE conversation_id = '$forkConversationId'"
    if ($copiedForkEventCount -ne 0) {
        throw "Fork copied $copiedForkEventCount legacy AgentMessage rows instead of reading the durable parent graph."
    }
    $forkHistory = Invoke-ApiData -Path "/student/projects/$projectId/agent/conversations/$forkConversationId/messages?limit=50"
    if ([string]$forkHistory.projectionVersion -ne 'durable-task-history-v1') {
        throw "Fork history did not expose the durable task-turn projection: $($forkHistory | ConvertTo-Json -Compress -Depth 8)"
    }
    $forkInheritedTaskIds = @($forkHistory.turns | Where-Object { [bool]$_.inherited } | ForEach-Object { [long]$_.taskId })
    foreach ($expectedTaskId in @($seedTaskId, $secondSeedTaskId, $thirdSeedTaskId)) {
        if ($forkInheritedTaskIds -notcontains [long]$expectedTaskId) {
            throw "Fork durable history omitted inherited task $expectedTaskId."
        }
    }
    if (@($forkInheritedTaskIds | Where-Object { $_ -gt $thirdSeedTaskId }).Count -ne 0) {
        throw 'Fork durable history crossed the immutable parent task boundary.'
    }

    $fourthSeedEvents = Invoke-AgentStream -Message '[acceptance:isolation:compaction-seed-4]' -ConversationId $conversationId
    $fourthSeedDone = Get-RequiredEvent -Events $fourthSeedEvents -Type 'DONE'
    $fourthSeedTaskId = [long](($fourthSeedEvents | Where-Object { $_.data.taskId } | Select-Object -First 1).data.taskId)
    $fourthSeedTask = Wait-TaskTerminal -TaskId $fourthSeedTaskId
    $fifthSeedEvents = Invoke-AgentStream -Message '[acceptance:isolation:compaction-seed-5]' -ConversationId $conversationId
    $fifthSeedDone = Get-RequiredEvent -Events $fifthSeedEvents -Type 'DONE'
    $fifthSeedTaskId = [long](($fifthSeedEvents | Where-Object { $_.data.taskId } | Select-Object -First 1).data.taskId)
    $fifthSeedTask = Wait-TaskTerminal -TaskId $fifthSeedTaskId

    $forkInheritedHistory = Get-DurableConversationHistoryContent -ConversationId $forkConversationId
    foreach ($expectedMarker in @('compaction-seed-1', 'compaction-seed-2', 'compaction-seed-3')) {
        if (-not $forkInheritedHistory.Contains($expectedMarker)) {
            throw "Fork durable history did not inherit boundary marker $expectedMarker without any legacy projection copy."
        }
    }
    foreach ($forbiddenMarker in @('compaction-seed-4', 'compaction-seed-5')) {
        if ($forkInheritedHistory.Contains($forbiddenMarker)) {
            throw "Fork durable history leaked post-boundary parent marker $forbiddenMarker."
        }
    }
    $evidence.durableForkBoundary = $true
    $evidence.durableForkParentTaskId = $thirdSeedTaskId

    $firstForkChildEvents = Invoke-AgentStream -Message '[acceptance:isolation:fork-child-1]' -ConversationId $forkConversationId
    Get-RequiredEvent -Events $firstForkChildEvents -Type 'DONE' | Out-Null
    $firstForkChildTaskId = [long](($firstForkChildEvents | Where-Object { $_.data.taskId } | Select-Object -First 1).data.taskId)
    $firstForkChildTask = Wait-TaskTerminal -TaskId $firstForkChildTaskId
    $secondForkChildEvents = Invoke-AgentStream -Message '[acceptance:isolation:fork-child-2]' -ConversationId $forkConversationId
    Get-RequiredEvent -Events $secondForkChildEvents -Type 'DONE' | Out-Null
    $secondForkChildTaskId = [long](($secondForkChildEvents | Where-Object { $_.data.taskId } | Select-Object -First 1).data.taskId)
    $secondForkChildTask = Wait-TaskTerminal -TaskId $secondForkChildTaskId

    $forkCombinedHistory = Get-DurableConversationHistoryContent -ConversationId $forkConversationId
    foreach ($expectedMarker in @('compaction-seed-1', 'compaction-seed-2', 'compaction-seed-3', 'fork-child-1', 'fork-child-2')) {
        if (-not $forkCombinedHistory.Contains($expectedMarker)) {
            throw "Fork durable history did not contain expected inherited/child marker $expectedMarker."
        }
    }
    foreach ($forbiddenMarker in @('compaction-seed-4', 'compaction-seed-5')) {
        if ($forkCombinedHistory.Contains($forbiddenMarker)) {
            throw "Fork durable history leaked post-boundary parent marker $forbiddenMarker after child execution."
        }
    }

    $forkCompaction = Invoke-ApiData -Path "/student/projects/$projectId/agent/conversations/$forkConversationId/compact" -Method POST -Body @{ modelConfigId = $configId }
    $forkCompactionTaskId = [long]$forkCompaction.taskId
    $forkCompactionTask = Wait-TaskTerminal -TaskId $forkCompactionTaskId
    if ([string]$forkCompactionTask.status -ne 'completed') {
        throw "Fork compaction task status was $($forkCompactionTask.status): $($forkCompactionTask | ConvertTo-Json -Depth 10 -Compress)"
    }
    $forkCompactionAuthorityCount = Get-AcceptanceSqlScalar -Sql (
        "SELECT COUNT(*) FROM t_agent_compaction_record WHERE task_id = $forkCompactionTaskId " +
        "AND conversation_id = '$forkConversationId' AND scope = 'conversation' AND status = 'completed' " +
        "AND source_max_task_id = $secondForkChildTaskId " +
        "AND compacted_head LIKE '%compaction-seed-1%' AND compacted_head LIKE '%compaction-seed-3%' " +
        "AND compacted_head LIKE '%fork-child-1%' AND retained_tail LIKE '%fork-child-2%'")
    if ($forkCompactionAuthorityCount -ne 1) {
        throw 'Fork compaction did not persist inherited parent history in its head and child history in its retained tail.'
    }
    $evidence.durableForkCompaction = $true
    $evidence.durableForkChildSourceMaxTaskId = $secondForkChildTaskId

    Restart-AcceptanceBackend
    $forkRestartHistory = Get-DurableConversationHistoryContent -ConversationId $forkConversationId
    if (-not $forkRestartHistory.Contains('fork-child-1') -or
        -not $forkRestartHistory.Contains('fork-child-2')) {
        throw 'Fork durable task history did not recover its child task turns after JVM restart.'
    }
    foreach ($forbiddenMarker in @('compaction-seed-4', 'compaction-seed-5')) {
        if ($forkRestartHistory.Contains($forbiddenMarker)) {
            throw "Fork durable history leaked post-boundary parent marker $forbiddenMarker after JVM restart."
        }
    }
    $forkCompactionAfterRestartCount = Get-AcceptanceSqlScalar -Sql (
        "SELECT COUNT(*) FROM t_agent_compaction_record WHERE task_id = $forkCompactionTaskId " +
        "AND conversation_id = '$forkConversationId' AND scope = 'conversation' AND status = 'completed' " +
        "AND source_max_task_id = $secondForkChildTaskId " +
        "AND compacted_head LIKE '%compaction-seed-1%' AND compacted_head LIKE '%compaction-seed-3%' " +
        "AND compacted_head LIKE '%fork-child-1%' AND retained_tail LIKE '%fork-child-2%'")
    if ($forkCompactionAfterRestartCount -ne 1) {
        throw 'Fork compaction head/tail authority was not preserved across JVM restart.'
    }
    $evidence.durableForkRestart = $true

    $studentId = Get-AcceptanceSqlScalar -Sql "SELECT student_id FROM t_student_project WHERE project_id = $projectId"
    $legacyConversationId = "legacy-$($runId.Substring(0, 20))"
    $legacyThinkPayload = '{"content":"legacy-visible-reasoning","summary":"<think>legacy-private-reasoning</think>legacy-visible-summary"}'
    $legacyFinalPayload = '{"content":"legacy-final-visible"}'
    Invoke-AcceptanceSql -Sql (
        "INSERT INTO t_agent_conversation " +
        "(conversation_id, student_id, project_id, title, mode, status, create_time, update_time) VALUES " +
        "('$legacyConversationId', $studentId, $projectId, 'Legacy acceptance conversation', 'build', 1, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)") | Out-Null
    Invoke-AcceptanceSql -Sql (
        "INSERT INTO t_agent_message (conversation_id, student_id, project_id, event_type, role, content, event_data, create_time) VALUES " +
        "('$legacyConversationId', $studentId, $projectId, 'USER', 'user', 'legacy-user-visible', NULL, CURRENT_TIMESTAMP)") | Out-Null
    Invoke-AcceptanceSql -Sql (
        "INSERT INTO t_agent_message (conversation_id, student_id, project_id, event_type, role, content, event_data, create_time) VALUES " +
        "('$legacyConversationId', $studentId, $projectId, 'THINK', 'assistant', 'legacy-visible-reasoning', " +
        "'$legacyThinkPayload', CURRENT_TIMESTAMP)") | Out-Null
    Invoke-AcceptanceSql -Sql (
        "INSERT INTO t_agent_message (conversation_id, student_id, project_id, event_type, role, content, event_data, create_time) VALUES " +
        "('$legacyConversationId', $studentId, $projectId, 'FINAL', 'assistant', 'legacy-final-visible', " +
        "'$legacyFinalPayload', CURRENT_TIMESTAMP)") | Out-Null

    $legacyHistoryHitBefore = Get-AcceptanceSqlScalar -Sql (
        "SELECT COALESCE((SELECT read_hit_count FROM t_agent_legacy_migration_gate " +
        "WHERE reader_key = 'legacy_history'), 0)")
    $legacyHistorySourceHitsBefore = Get-AcceptanceSqlScalar -Sql (
        "SELECT COALESCE((SELECT source_item_hit_count FROM t_agent_legacy_migration_gate " +
        "WHERE reader_key = 'legacy_history'), 0)")
    $legacyRowProbe = (Invoke-AcceptanceSql -Sql (
        "SELECT conversation_id, student_id, project_id, status, history_projection_version " +
        "FROM t_agent_conversation WHERE conversation_id = '$legacyConversationId'") | Out-String)
    try {
        $legacyHistory = Invoke-ApiData -Path "/student/projects/$projectId/agent/conversations/$legacyConversationId/messages?limit=20"
    } catch {
        throw "Legacy first read failed with row probe: $legacyRowProbe"
    }
    $legacyTurns = @($legacyHistory.turns)
    if ([string]$legacyHistory.projectionVersion -ne 'durable-task-history-v1' -or
        -not [bool]$legacyHistory.legacyMigrated -or $legacyTurns.Count -ne 1) {
        throw "Legacy history did not migrate into one durable task turn: probe=$legacyRowProbe response=$($legacyHistory | ConvertTo-Json -Depth 20 -Compress)"
    }
    $legacyTurn = $legacyTurns[0]
    $legacyTaskId = [long]$legacyTurn.taskId
    $legacyEventTypes = @($legacyTurn.events | ForEach-Object { [string]$_.eventType })
    $legacyHistoryJson = $legacyHistory | ConvertTo-Json -Depth 30 -Compress
    if ([string]$legacyTurn.userContent -ne 'legacy-user-visible' -or
        $legacyEventTypes -notcontains 'THINK' -or $legacyEventTypes -notcontains 'FINAL' -or
        -not $legacyHistoryJson.Contains('legacy-final-visible') -or
        $legacyHistoryJson.Contains('legacy-private-reasoning')) {
        throw "Legacy durable projection did not preserve public content or leaked private reasoning: $legacyHistoryJson"
    }
    $legacyTaskCount = Get-AcceptanceSqlScalar -Sql (
        "SELECT COUNT(*) FROM t_agent_task WHERE conversation_id = '$legacyConversationId' AND mode = 'legacy_import'")
    $legacyEventCount = Get-AcceptanceSqlScalar -Sql "SELECT COUNT(*) FROM t_agent_run_event WHERE task_id = $legacyTaskId"
    $legacyMarkerCount = Get-AcceptanceSqlScalar -Sql (
        "SELECT COUNT(*) FROM t_agent_conversation WHERE conversation_id = '$legacyConversationId' " +
        "AND history_projection_version = 'durable-v1' AND history_migrated_at IS NOT NULL")
    if ($legacyTaskCount -ne 1 -or $legacyEventCount -ne 2 -or $legacyMarkerCount -ne 1) {
        throw "Legacy migration authority mismatch: tasks=$legacyTaskCount events=$legacyEventCount marker=$legacyMarkerCount"
    }
    $legacyHistoryHitAfterFirstRead = Get-AcceptanceSqlScalar -Sql (
        "SELECT read_hit_count FROM t_agent_legacy_migration_gate WHERE reader_key = 'legacy_history'")
    $legacyHistorySourceHitsAfterFirstRead = Get-AcceptanceSqlScalar -Sql (
        "SELECT source_item_hit_count FROM t_agent_legacy_migration_gate WHERE reader_key = 'legacy_history'")
    if ($legacyHistoryHitAfterFirstRead -ne ($legacyHistoryHitBefore + 1) -or
        $legacyHistorySourceHitsAfterFirstRead -ne ($legacyHistorySourceHitsBefore + 3)) {
        throw "Legacy history reader telemetry mismatch after first migration: hits=$legacyHistoryHitAfterFirstRead sourceHits=$legacyHistorySourceHitsAfterFirstRead"
    }

    $legacySecondRead = Invoke-ApiData -Path "/student/projects/$projectId/agent/conversations/$legacyConversationId/messages?limit=20"
    $legacySecondTurns = @($legacySecondRead.turns)
    $legacySecondTaskCount = Get-AcceptanceSqlScalar -Sql (
        "SELECT COUNT(*) FROM t_agent_task WHERE conversation_id = '$legacyConversationId' AND mode = 'legacy_import'")
    $legacySecondEventCount = Get-AcceptanceSqlScalar -Sql "SELECT COUNT(*) FROM t_agent_run_event WHERE task_id = $legacyTaskId"
    $legacyHistoryHitAfterSecondRead = Get-AcceptanceSqlScalar -Sql (
        "SELECT read_hit_count FROM t_agent_legacy_migration_gate WHERE reader_key = 'legacy_history'")
    if ([bool]$legacySecondRead.legacyMigrated -or $legacySecondTurns.Count -ne 1 -or
        [long]$legacySecondTurns[0].taskId -ne $legacyTaskId -or
        $legacySecondTaskCount -ne $legacyTaskCount -or $legacySecondEventCount -ne $legacyEventCount -or
        $legacyHistoryHitAfterSecondRead -ne $legacyHistoryHitAfterFirstRead) {
        throw 'Repeated legacy history read was not idempotent or re-hit the retired reader.'
    }
    $evidence.legacyHistoryMigration = $true
    $evidence.legacyHistoryReaderHitOnce = $true
    $evidence.legacyHistoryMigrationTaskId = $legacyTaskId

    # 删除 legacy 行并验证：H2 Shell 对 0 行 DELETE 仍返回 exit 0 且无错误，必须用 Update count 核对，
    # 否则偶发的锁/可见性抖动会把失败的清理静默吞掉，后续重启断言拿到 rows=3。
    $legacyRowsBeforeDelete = Get-AcceptanceSqlScalar -Sql "SELECT COUNT(*) FROM t_agent_message WHERE conversation_id = '$legacyConversationId'"
    $legacyDeleteOutput = @()
    $legacyDeleteAttempt = 0
    $legacyRowsRemaining = $legacyRowsBeforeDelete
    while ($legacyRowsRemaining -ne 0 -and $legacyDeleteAttempt -lt 4) {
        $legacyDeleteAttempt++
        $legacyDeleteOutput = @(Invoke-AcceptanceSql -Sql "DELETE FROM t_agent_message WHERE conversation_id = '$legacyConversationId'")
        $legacyRowsRemaining = Get-AcceptanceSqlScalar -Sql "SELECT COUNT(*) FROM t_agent_message WHERE conversation_id = '$legacyConversationId'"
        if ($legacyRowsRemaining -ne 0) { Start-Sleep -Milliseconds 600 }
    }
    if ($legacyRowsRemaining -ne 0) {
        throw "Legacy message cleanup did not remove the rows: before=$legacyRowsBeforeDelete remaining=$legacyRowsRemaining attempts=$legacyDeleteAttempt deleteOutput=$($legacyDeleteOutput -join ' | ')"
    }
    Restart-AcceptanceBackend
    $legacyAfterRestart = Invoke-ApiData -Path "/student/projects/$projectId/agent/conversations/$legacyConversationId/messages?limit=20"
    $legacyRestartTurns = @($legacyAfterRestart.turns)
    $legacyRowsAfterDelete = Get-AcceptanceSqlScalar -Sql "SELECT COUNT(*) FROM t_agent_message WHERE conversation_id = '$legacyConversationId'"
    $legacyTasksAfterRestart = Get-AcceptanceSqlScalar -Sql (
        "SELECT COUNT(*) FROM t_agent_task WHERE conversation_id = '$legacyConversationId' AND mode = 'legacy_import'")
    $legacyEventsAfterRestart = Get-AcceptanceSqlScalar -Sql "SELECT COUNT(*) FROM t_agent_run_event WHERE task_id = $legacyTaskId"
    $legacyRestartJson = $legacyAfterRestart | ConvertTo-Json -Depth 30 -Compress
    $legacyHistoryHitAfterRestart = Get-AcceptanceSqlScalar -Sql (
        "SELECT read_hit_count FROM t_agent_legacy_migration_gate WHERE reader_key = 'legacy_history'")
    if ($legacyRowsAfterDelete -ne 0 -or $legacyRestartTurns.Count -ne 1 -or
        [long]$legacyRestartTurns[0].taskId -ne $legacyTaskId -or
        [string]$legacyRestartTurns[0].userContent -ne 'legacy-user-visible' -or
        $legacyTasksAfterRestart -ne 1 -or $legacyEventsAfterRestart -ne 2 -or
        $legacyHistoryHitAfterRestart -ne $legacyHistoryHitAfterFirstRead -or
        -not $legacyRestartJson.Contains('legacy-final-visible') -or
        $legacyRestartJson.Contains('legacy-private-reasoning')) {
        throw "Migrated history did not survive legacy-row deletion/JVM restart or re-hit the reader: rows=$legacyRowsAfterDelete turns=$($legacyRestartTurns.Count) tasks=$legacyTasksAfterRestart events=$legacyEventsAfterRestart hitBefore=$legacyHistoryHitAfterFirstRead hitAfterRestart=$legacyHistoryHitAfterRestart json=$legacyRestartJson"
    }
    $evidence.legacyHistoryMigrationRestart = $true

    $userReadinessStatus = Get-ApiStatusCode -Path '/admin/agent/runtime/legacy-migration-readiness'
    if ($userReadinessStatus -ne 403) {
        throw "Ordinary USER received HTTP $userReadinessStatus from the global legacy migration readiness endpoint."
    }
    $evidence.legacyMigrationUserForbidden = $true
    $userToken = $token
    try {
        Invoke-AcceptanceSql -Sql "UPDATE t_user SET role = 'ADMIN', update_time = CURRENT_TIMESTAMP WHERE user_id = $studentId" | Out-Null
        $adminLogin = Invoke-ApiData -Path '/auth/login' -Method POST -Anonymous -Body @{
            username = $username; password = $password
        }
        $token = [string]$adminLogin.token
        if ([string]::IsNullOrWhiteSpace($token)) {
            throw 'Admin re-login did not return a JWT.'
        }
        $readiness = Invoke-ApiData -Path '/admin/agent/runtime/legacy-migration-readiness'
        $historyReadiness = @($readiness.readers | Where-Object { [string]$_.readerKey -eq 'legacy_history' }) | Select-Object -First 1
        $checkpointReadiness = @($readiness.readers | Where-Object { [string]$_.readerKey -eq 'legacy_checkpoint' }) | Select-Object -First 1
        if (-not $historyReadiness -or -not $checkpointReadiness -or [bool]$readiness.readyForRemoval -or
            [long]$historyReadiness.pendingSources -ne 0 -or
            [long]$historyReadiness.gate.readHitCount -ne $legacyHistoryHitAfterFirstRead -or
            [long]$checkpointReadiness.pendingSources -ne 0 -or
            [long]$checkpointReadiness.coveredSources -lt 1 -or
            [long]$checkpointReadiness.unownedSources -ne 0 -or
            [long]$checkpointReadiness.invalidSources -ne 0 -or
            [long]$checkpointReadiness.gate.readHitCount -ne $legacyCheckpointHitAfterFirstResume -or
            [string]::IsNullOrWhiteSpace([string]$historyReadiness.gate.zeroInventorySince) -or
            [string]::IsNullOrWhiteSpace([string]$checkpointReadiness.gate.zeroInventorySince)) {
            throw "ADMIN legacy migration readiness report mismatch: $($readiness | ConvertTo-Json -Depth 12 -Compress)"
        }
        $evidence.legacyMigrationAdminReport = $true
    } finally {
        $token = $userToken
        Invoke-AcceptanceSql -Sql "UPDATE t_user SET role = 'USER', update_time = CURRENT_TIMESTAMP WHERE user_id = $studentId" | Out-Null
    }

    $compaction = Invoke-ApiData -Path "/student/projects/$projectId/agent/conversations/$conversationId/compact" -Method POST -Body @{ modelConfigId = $configId }
    $compactionTaskId = [long]$compaction.taskId
    $compactionTask = Wait-TaskTerminal -TaskId $compactionTaskId
    if ($compactionTask.status -ne 'completed') {
        $compactionFailure = $compactionTask | ConvertTo-Json -Depth 10 -Compress
        throw "Manual compaction task status was $($compactionTask.status): $compactionFailure"
    }
    $conversationCompactionCount = Get-AcceptanceSqlScalar -Sql (
        "SELECT COUNT(*) FROM t_agent_compaction_record WHERE task_id = $compactionTaskId " +
        "AND scope = 'conversation' AND status = 'completed' AND source_max_task_id = $fifthSeedTaskId " +
        "AND source_max_sequence = -1 AND estimated_tokens_after < estimated_tokens_before " +
        "AND LENGTH(summary) > 0 AND LENGTH(compacted_head) > 2 AND LENGTH(retained_tail) > 2")
    if ($conversationCompactionCount -ne 1) {
        throw 'Manual compaction did not persist one completed conversation-scope authority record with the stable task boundary.'
    }
    $recordExecutionEpoch = Get-AcceptanceSqlScalar -Sql "SELECT execution_epoch FROM t_agent_compaction_record WHERE task_id = $compactionTaskId AND scope = 'conversation'"
    $taskExecutionEpoch = Get-AcceptanceSqlScalar -Sql "SELECT execution_epoch FROM t_agent_task WHERE task_id = $compactionTaskId"
    if ($recordExecutionEpoch -le 0 -or $recordExecutionEpoch -ne $taskExecutionEpoch) {
        throw "Manual compaction record was not fenced by the task execution lease: record=$recordExecutionEpoch task=$taskExecutionEpoch"
    }
    $legacyProjectionCount = Get-AcceptanceSqlScalar -Sql (
        "SELECT COUNT(*) FROM t_agent_message WHERE conversation_id = '$conversationId' " +
        "AND event_type = 'COMPACTION_SUMMARY' AND event_data LIKE '%$compactionTaskId%'")
    if ($legacyProjectionCount -ne 0) {
        throw 'Manual compaction wrote a retired AgentMessage compatibility projection.'
    }
    $compactionHistory = Invoke-ApiData -Path "/student/projects/$projectId/agent/conversations/$conversationId/messages?limit=50"
    $compactionHistoryTurn = @($compactionHistory.turns | Where-Object { [long]$_.taskId -eq $compactionTaskId })
    $compactionHistoryEvents = @($compactionHistoryTurn.events | Where-Object { [string]$_.eventType -eq 'COMPACTION_COMPLETED' })
    if ([string]$compactionHistory.projectionVersion -ne 'durable-task-history-v1' -or
        $compactionHistoryTurn.Count -ne 1 -or $compactionHistoryEvents.Count -ne 1) {
        throw 'Manual compaction was not visible through the durable task-turn history projection.'
    }
    $compactionAudit = @($compactionTask.compactions | Where-Object {
        [string]$_.scope -eq 'conversation' -and [long]$_.sourceMaxTaskId -eq $fifthSeedTaskId
    })
    if ($compactionAudit.Count -ne 1) {
        throw 'Task detail did not expose the safe conversation-scope compaction audit projection.'
    }
    $evidence.manualCompaction = $true
    $evidence.manualCompactionAuthority = $true
    $evidence.manualCompactionSourceMaxTaskId = $fifthSeedTaskId
    $evidence.manualCompactionExecutionEpoch = $recordExecutionEpoch

    if ($compactionConfigId) { Invoke-ApiData -Path "/student/model-configs/$compactionConfigId" -Method DELETE | Out-Null; $compactionConfigId = $null }
    if ($smallConfigId) { Invoke-ApiData -Path "/student/model-configs/$smallConfigId" -Method DELETE | Out-Null; $smallConfigId = $null }
    if ($unconfiguredConfigId) { Invoke-ApiData -Path "/student/model-configs/$unconfiguredConfigId" -Method DELETE | Out-Null; $unconfiguredConfigId = $null }
    Invoke-ApiData -Path "/student/model-configs/$configId" -Method DELETE | Out-Null
    $configId = $null
    Invoke-ApiData -Path "/student/projects/$projectId" -Method DELETE | Out-Null
    $projectId = $null
    $evidence.cleanup = $true

    if (-not $SkipNormalProfileCheck) {
        Stop-AcceptanceBackend
        Start-AcceptanceBackend -Profile 'local'
        $providers = Invoke-ApiData -Path '/student/model-configs/providers'
        $providerKeys = @($providers.PSObject.Properties.Name)
        $providerIds = @($providers.PSObject.Properties | ForEach-Object { $_.Value.id })
        if ($providerKeys -contains 'acceptance_scripted' -or $providerIds -contains 'acceptance_scripted') {
            throw '普通 local profile 暴露了 acceptance_scripted provider。'
        }
        $evidence.normalProfileProviderIsolation = $true
    }

    $evidence | ConvertTo-Json -Depth 10
    $script:evidenceReported = $true
} finally {
    try {
        if ($backendProcess -and -not $backendProcess.HasExited -and $token) {
            if ($compactionConfigId) {
                Invoke-ApiData -Path "/student/model-configs/$compactionConfigId" -Method DELETE | Out-Null
                if ($configId -eq $compactionConfigId) { $configId = $null }
            }
            if ($smallConfigId) { Invoke-ApiData -Path "/student/model-configs/$smallConfigId" -Method DELETE | Out-Null }
            if ($unconfiguredConfigId) { Invoke-ApiData -Path "/student/model-configs/$unconfiguredConfigId" -Method DELETE | Out-Null }
            if ($configId) { Invoke-ApiData -Path "/student/model-configs/$configId" -Method DELETE | Out-Null }
            if ($projectId) { Invoke-ApiData -Path "/student/projects/$projectId" -Method DELETE | Out-Null }
        }
    } catch {
        Write-Warning "验收资源清理失败：$($_.Exception.Message)"
    }
    try { Stop-AcceptanceBackend } catch { Write-Warning $_.Exception.Message }
    try { Stop-AcceptanceDatabase } catch { Write-Warning "Acceptance database shutdown failed: $($_.Exception.Message)" }
    try { Stop-AcceptanceRedis } catch { Write-Warning "Acceptance Redis shutdown failed: $($_.Exception.Message)" }
    if (-not $script:evidenceReported -and $databaseRoot -and (Test-Path -LiteralPath $databaseRoot)) {
        # 失败时保留数据库现场供事后排查（偶发 legacy 清理竞态）。
        $preserveRoot = Join-Path ([IO.Path]::GetTempPath()) "labex-agent-db-preserve-$runId"
        try {
            New-Item -ItemType Directory -Force -Path $preserveRoot | Out-Null
            Copy-Item -Path (Join-Path $databaseRoot '*') -Destination $preserveRoot -Recurse -Force -ErrorAction SilentlyContinue
            Write-Host "[preserve] acceptance database copied to $preserveRoot"
        } catch {
            Write-Warning "Acceptance database preservation failed: $($_.Exception.Message)"
        }
    }
    try { Remove-OwnedWorkspace } catch { Write-Warning "Acceptance workspace cleanup failed: $($_.Exception.Message)" }
}
