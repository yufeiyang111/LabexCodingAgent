# 第七轮验收：一次跑完「选工作区 → 展开 src → 开三个标签 → 光标落位 → 折叠 / 展开侧栏」。
#
# 用法：powershell -File r7-flow.ps1 -TargetPid <pid> -Phase setup|collapse
#
# setup    ：选工作区、展开 src、打开 main.go / util.go / README.md，光标停在 main.go 第 9 行
# collapse ：把 Activity Bar 折叠成窄条（验证动画与折叠态）
# expand   ：再展开回来
#
# 只对隔离的 $env:TEMP\labex-r7 生效。

param(
  [Parameter(Mandatory = $true)][int]$TargetPid,
  [Parameter(Mandatory = $true)][ValidateSet('setup', 'collapse', 'expand')][string]$Phase
)

$ErrorActionPreference = 'Stop'
$inputScript = Join-Path $PSScriptRoot 'r7-input.ps1'

function Click([int]$x, [int]$y) {
  & powershell.exe -NoProfile -ExecutionPolicy Bypass -File $inputScript -TargetPid $TargetPid -Action click -X $x -Y $y 2>&1 | Out-Null
  Start-Sleep -Milliseconds 700
}

function ClickAt([int]$x, [int]$y) {
  & powershell.exe -NoProfile -ExecutionPolicy Bypass -File $inputScript -TargetPid $TargetPid -Action click -X $x -Y $y 2>&1 | Out-Null
  Start-Sleep -Milliseconds 1100
}

switch ($Phase) {
  'setup' {
    # 打开工作区下拉 → 选 ws。
    ClickAt 470 69
    ClickAt 470 228
    # 展开 src。
    ClickAt 355 182
    # 打开 main.go，光标停到第 9 行第 12 列。
    ClickAt 355 213
    ClickAt 940 395
    # 再开 util.go 与 README.md，凑三个标签。
    ClickAt 355 245
    ClickAt 355 277
  }
  'collapse' {
    Click 55 932
  }
  'expand' {
    Click 55 932
  }
}

Write-Output "flow=$Phase done"
