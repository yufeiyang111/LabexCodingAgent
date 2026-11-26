[CmdletBinding()]
param(
    [int]$BackendPort = 18080,
    [int]$FrontendPort = 13000,
    [int]$CdpPort = 19226,
    [int]$TimeoutSeconds = 120,
    [string]$ScreenshotDir = ''
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$repoRoot = (Resolve-Path (Join-Path $PSScriptRoot '..\..')).Path
$frontendRoot = Join-Path $repoRoot 'frontend'
$backendDir = Join-Path $repoRoot 'backend'
$cmdlineFile = Join-Path $backendDir 'current_cmdline.txt'
if (-not (Test-Path -LiteralPath $cmdlineFile)) {
    throw "缺少 $cmdlineFile，无法启动隔离后端。"
}

$rawCmd = (Get-Content -LiteralPath $cmdlineFile -Raw).Trim()
if ($rawCmd -match '^("?[^"]+?java(?:\.exe)?"?)\s+(.*)$') {
    $javaExe = $matches[1].Trim('"')
    $baseJavaArgs = $matches[2]
} else {
    throw "无法从 $cmdlineFile 解析 java 命令。"
}
if (-not (Test-Path -LiteralPath $javaExe)) {
    throw "java 不存在：$javaExe"
}

$h2JarMatch = [regex]::Match($baseJavaArgs, '[^;"\s]+h2-[^;"\s]+\.jar')
if (-not $h2JarMatch.Success) {
    throw "未能从 $cmdlineFile 定位 h2 jar。"
}
$h2JarPath = $h2JarMatch.Value

$runId = [Guid]::NewGuid().ToString('N')
$logRoot = Join-Path ([IO.Path]::GetTempPath()) "labex-s7-browser-runtime-$runId"
$workspaceRoot = Join-Path $repoRoot "workspaces\s7-browser-$runId"
$databaseRoot = Join-Path $workspaceRoot '.acceptance-db'
New-Item -ItemType Directory -Force -Path $logRoot, $databaseRoot | Out-Null

function Test-PortFree {
    param([int]$Port)
    $listener = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, $Port)
    try { $listener.Start(); return $true } catch [Net.Sockets.SocketException] { return $false } finally { try { $listener.Stop() } catch { } }
}

function Assert-PortFree {
    param([int]$Port)
    if (-not (Test-PortFree -Port $Port)) { throw "端口 $Port 已被占用，验收脚本拒绝接管。" }
}

function Stop-OwnedProcessTree {
    param([int]$RootProcessId)
    $children = @(Get-CimInstance Win32_Process -Filter "ParentProcessId=$RootProcessId" -ErrorAction SilentlyContinue)
    foreach ($child in $children) { Stop-OwnedProcessTree -RootProcessId ([int]$child.ProcessId) }
    Stop-Process -Id $RootProcessId -Force -ErrorAction SilentlyContinue
}

function Wait-Http {
    param([string]$Uri, [string]$Method = 'GET', [string]$Body = '')
    $deadline = [DateTime]::UtcNow.AddSeconds($TimeoutSeconds)
    while ([DateTime]::UtcNow -lt $deadline) {
        try {
            $parameters = @{ Uri = $Uri; Method = $Method; UseBasicParsing = $true; TimeoutSec = 3 }
            if ($Body) { $parameters.ContentType = 'application/json'; $parameters.Body = $Body }
            $response = Invoke-WebRequest @parameters
            if ($response.StatusCode -ge 100 -and $response.StatusCode -lt 600) { return }
        } catch {
            if ($_.Exception.Response -ne $null) { return }
            Start-Sleep -Milliseconds 300
        }
    }
    throw "服务未在 $TimeoutSeconds 秒内就绪：$Uri"
}

$redisPortProbe = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, 0)
$redisPortProbe.Start()
$redisPort = ([Net.IPEndPoint]$redisPortProbe.LocalEndpoint).Port
$redisPortProbe.Stop()

$h2PortProbe = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, 0)
$h2PortProbe.Start()
$h2Port = ([Net.IPEndPoint]$h2PortProbe.LocalEndpoint).Port
$h2PortProbe.Stop()

$redisPidPath = "/tmp/labex-s7-redis-$runId.pid"
$redisLogPath = "/tmp/labex-s7-redis-$runId.log"
$redisStarted = $false
$h2Process = $null
$backendProcess = $null
$viteProcess = $null

$schemaSource = Join-Path $repoRoot 'backend\src\main\resources\sql\schema.sql'
$schemaText = [IO.File]::ReadAllText($schemaSource, [Text.Encoding]::UTF8)
if (-not $schemaText.Contains('pattern(191)')) { throw 'schema.sql 缺少 pattern(191) 兼容标记。' }
$h2SchemaPath = Join-Path $databaseRoot 'schema-h2.sql'
[IO.File]::WriteAllText($h2SchemaPath, $schemaText.Replace('pattern(191)', 'pattern'), [Text.UTF8Encoding]::new($false))

$dataSource = Join-Path $repoRoot 'backend\src\main\resources\sql\data.sql'
$dataText = [IO.File]::ReadAllText($dataSource, [Text.Encoding]::UTF8)
$upsertPattern = '(?s)(INSERT INTO t_tutorial_document \([^\r\n]+\)\s*VALUES\s*\(.*?\))\s*ON DUPLICATE KEY UPDATE\s*.*?;'
$h2DataText = [regex]::Replace($dataText, $upsertPattern, { param($match) $match.Groups[1].Value + ';' })
$h2DataText = $h2DataText -replace '(?i)\bIF\s*\(', 'CASE WHEN '
$h2DataPath = Join-Path $databaseRoot 'data-h2.sql'
[IO.File]::WriteAllText($h2DataPath, $h2DataText, [Text.UTF8Encoding]::new($false))

try {
    Assert-PortFree -Port $BackendPort
    Assert-PortFree -Port $FrontendPort
    Assert-PortFree -Port $CdpPort

    & wsl.exe -d Debian -e sh -lc "redis-server --bind 127.0.0.1 --port $redisPort --save '' --appendonly no --daemonize yes --pidfile $redisPidPath --logfile $redisLogPath"
    if ($LASTEXITCODE -ne 0) { throw "无法在 WSL Debian 启动隔离 Redis。" }
    $redisStarted = $true

    $h2Process = Start-Process -FilePath $javaExe -ArgumentList @(
        '-Xms64m', '-Xmx256m', '-cp', $h2JarPath, 'org.h2.tools.Server',
        '-tcp', '-tcpPort', [string]$h2Port, '-baseDir', $databaseRoot, '-ifNotExists'
    ) -PassThru -WindowStyle Hidden -RedirectStandardOutput (Join-Path $logRoot 'h2.out.log') -RedirectStandardError (Join-Path $logRoot 'h2.err.log')

    $deadline = [DateTime]::UtcNow.AddSeconds(20)
    $h2Ready = $false
    while (-not $h2Ready -and [DateTime]::UtcNow -lt $deadline) {
        Start-Sleep -Milliseconds 150
        try {
            $probe = [Net.Sockets.TcpClient]::new()
            $probe.Connect('127.0.0.1', $h2Port)
            $probe.Dispose()
            $h2Ready = $true
        } catch { }
    }
    if (-not $h2Ready) { throw "H2 未在端口 $h2Port 就绪。" }

    $h2Url = "jdbc:h2:tcp://127.0.0.1:$h2Port/$($databaseRoot.Replace('\', '/'))/labex-agent;MODE=MySQL;DATABASE_TO_LOWER=TRUE;DEFAULT_NULL_ORDERING=HIGH;DB_CLOSE_ON_EXIT=FALSE"
    $springArgs = @(
        "--server.port=$BackendPort",
        '--spring.profiles.active=acceptance,local',
        "--labex-agent.project-base-path=$workspaceRoot",
        "--labex-agent.instance-id=s7-browser-$runId",
        "--labex-agent.cors.allowed-origins=http://127.0.0.1:$FrontendPort",
        "--labex-agent.websocket.allowed-origins=http://127.0.0.1:$FrontendPort",
        "--labex-agent.auth.redis-url=redis://127.0.0.1:$redisPort",
        "--spring.data.redis.url=redis://127.0.0.1:$redisPort",
        '--labex-agent.auth.invite-code-enabled=false',
        '--spring.datasource.driver-class-name=org.h2.Driver',
        "--spring.datasource.url=$h2Url",
        '--spring.datasource.username=sa',
        '--spring.datasource.password=',
        '--spring.sql.init.mode=always',
        "--spring.sql.init.schema-locations=file:$($h2SchemaPath.Replace('\', '/'))",
        "--spring.sql.init.data-locations=file:$($h2DataPath.Replace('\', '/'))"
    )
    $fullBackendArgs = "$baseJavaArgs " + ($springArgs -join ' ')
    $backendProcess = Start-Process -FilePath $javaExe -ArgumentList $fullBackendArgs -WorkingDirectory $backendDir -PassThru -WindowStyle Hidden `
        -RedirectStandardOutput (Join-Path $logRoot 'backend.out.log') -RedirectStandardError (Join-Path $logRoot 'backend.err.log')

    $oldApiTarget = $env:VITE_API_TARGET
    $oldFrontendPort = $env:ACCEPTANCE_FRONTEND_PORT
    try {
        $env:VITE_API_TARGET = "http://127.0.0.1:$BackendPort"
        $env:ACCEPTANCE_FRONTEND_PORT = [string]$FrontendPort
        $viteStdin = Join-Path $logRoot 'vite.stdin'
        [IO.File]::WriteAllText($viteStdin, '')
        $viteProcess = Start-Process -FilePath 'npm.cmd' -ArgumentList @('run', 'dev', '--', '--host', '127.0.0.1', '--clearScreen', 'false', '--strictPort') `
            -WorkingDirectory $frontendRoot -PassThru -WindowStyle Hidden -RedirectStandardInput $viteStdin `
            -RedirectStandardOutput (Join-Path $logRoot 'vite.out.log') -RedirectStandardError (Join-Path $logRoot 'vite.err.log')
    } finally {
        $env:VITE_API_TARGET = $oldApiTarget
        $env:ACCEPTANCE_FRONTEND_PORT = $oldFrontendPort
    }

    Wait-Http -Uri "http://127.0.0.1:$BackendPort/api/auth/login" -Method POST -Body '{}'
    Wait-Http -Uri "http://127.0.0.1:$FrontendPort/login"

    $nodeArgs = @(
        (Join-Path $frontendRoot 'scripts\acceptance\sync-s7-browser-acceptance.mjs'),
        '--api', "http://127.0.0.1:$BackendPort/api",
        '--ui', "http://127.0.0.1:$FrontendPort",
        '--cdp-port', [string]$CdpPort
    )
    if ($ScreenshotDir) {
        $nodeArgs += @('--screenshot-dir', $ScreenshotDir)
    }

    & node.exe @nodeArgs
    if ($LASTEXITCODE -ne 0) {
        throw "S7 浏览器验收脚本退出码 $LASTEXITCODE（日志目录：$logRoot）"
    }
} finally {
    foreach ($proc in @($viteProcess, $backendProcess, $h2Process)) {
        if ($proc -and -not $proc.HasExited) {
            Stop-OwnedProcessTree -RootProcessId $proc.Id
            try { $proc.WaitForExit(10000) | Out-Null } catch { }
        }
    }
    if ($redisStarted) {
        & wsl.exe -d Debian -e sh -lc "redis-cli -h 127.0.0.1 -p $redisPort shutdown nosave >/dev/null 2>&1 || true" | Out-Null
    }
    $resolvedWs = [IO.Path]::GetFullPath($workspaceRoot)
    if ([IO.Directory]::Exists($resolvedWs) -and [IO.Path]::GetFileName($resolvedWs).StartsWith('s7-browser-')) {
        Remove-Item -LiteralPath $resolvedWs -Recurse -Force -ErrorAction SilentlyContinue
    }
}
