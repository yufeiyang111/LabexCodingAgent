# 第七轮验收：对真实窗口发鼠标 / 键盘输入。
#
# 用法：powershell -File r7-input.ps1 -TargetPid <pid> -Action click -X 100 -Y 137
#       powershell -File r7-input.ps1 -TargetPid <pid> -Action keys -Text "main.go"
#       powershell -File r7-input.ps1 -TargetPid <pid> -Action key -Key Enter
#
# 坐标是窗口客户区坐标，脚本自己加 ClientToScreen 的偏移。
# 输入走 mouse_event / keybd_event：SendInput 的 INPUT 是联合体，P/Invoke 里手写结构
# 很容易把 cbSize 算错，那样 SendInput 直接返回 0 且不报错——静默失败比慢一点更糟。

param(
  [Parameter(Mandatory = $true)][int]$TargetPid,
  [Parameter(Mandatory = $true)][ValidateSet('click', 'dblclick', 'rightclick', 'keys', 'key', 'wheel', 'combo')][string]$Action,
  [int]$X = 0,
  [int]$Y = 0,
  [string]$Text = '',
  [string]$Key = '',
  [int]$Delta = 0,
  [switch]$Ctrl
)

$ErrorActionPreference = 'Stop'

Add-Type @"
using System;
using System.Runtime.InteropServices;
public class Win32R7In {
  [DllImport("user32.dll")] public static extern bool SetProcessDpiAwarenessContext(IntPtr value);
  [DllImport("user32.dll")] public static extern bool SetForegroundWindow(IntPtr hWnd);
  [DllImport("user32.dll")] public static extern bool ShowWindow(IntPtr hWnd, int cmd);
  [DllImport("user32.dll")] public static extern bool ClientToScreen(IntPtr hWnd, ref POINT point);
  [DllImport("user32.dll")] public static extern bool SetCursorPos(int x, int y);
  [DllImport("user32.dll")] public static extern void mouse_event(uint flags, int dx, int dy, int data, UIntPtr extra);
  [DllImport("user32.dll")] public static extern void keybd_event(byte vk, byte scan, uint flags, UIntPtr extra);
  [StructLayout(LayoutKind.Sequential)] public struct POINT { public int X, Y; }
}
"@

try { [Win32R7In]::SetProcessDpiAwarenessContext([IntPtr](-4)) | Out-Null } catch { }

$proc = Get-Process -Id $TargetPid -ErrorAction Stop
$hwnd = $proc.MainWindowHandle
if ($hwnd -eq [IntPtr]::Zero) { throw "进程 $TargetPid 还没有主窗口" }
[Win32R7In]::ShowWindow($hwnd, 9) | Out-Null
[Win32R7In]::SetForegroundWindow($hwnd) | Out-Null
Start-Sleep -Milliseconds 250

$origin = New-Object Win32R7In+POINT
[Win32R7In]::ClientToScreen($hwnd, [ref]$origin) | Out-Null
$screenX = $origin.X + $X
$screenY = $origin.Y + $Y

$LEFTDOWN = 0x0002
$LEFTUP = 0x0004
$RIGHTDOWN = 0x0008
$RIGHTUP = 0x0010
$WHEEL = 0x0800
$KEYUP = 0x0002

$VK = @{
  'Enter' = 0x0D; 'Escape' = 0x1B; 'Tab' = 0x09; 'Back' = 0x08
  'Up' = 0x26; 'Down' = 0x28; 'Left' = 0x25; 'Right' = 0x27
  'Home' = 0x24; 'End' = 0x23; 'Delete' = 0x2E
  'PageDown' = 0x22; 'PageUp' = 0x21
  'Ctrl' = 0x11; 'Shift' = 0x10; 'V' = 0x56; 'S' = 0x53; 'P' = 0x50; 'B' = 0x42
}

function Invoke-Key([string]$name) {
  if (-not $VK.ContainsKey($name)) { throw "不支持的按键：$name" }
  $code = [byte]$VK[$name]
  [Win32R7In]::keybd_event($code, 0, 0, [UIntPtr]::Zero)
  Start-Sleep -Milliseconds 25
  [Win32R7In]::keybd_event($code, 0, $KEYUP, [UIntPtr]::Zero)
}

function Set-Position() {
  [Win32R7In]::SetCursorPos($screenX, $screenY) | Out-Null
  Start-Sleep -Milliseconds 70
}

switch ($Action) {
  'click' {
    Set-Position
    [Win32R7In]::mouse_event($LEFTDOWN, 0, 0, 0, [UIntPtr]::Zero)
    Start-Sleep -Milliseconds 30
    [Win32R7In]::mouse_event($LEFTUP, 0, 0, 0, [UIntPtr]::Zero)
  }
  'dblclick' {
    Set-Position
    [Win32R7In]::mouse_event($LEFTDOWN, 0, 0, 0, [UIntPtr]::Zero)
    [Win32R7In]::mouse_event($LEFTUP, 0, 0, 0, [UIntPtr]::Zero)
    Start-Sleep -Milliseconds 90
    [Win32R7In]::mouse_event($LEFTDOWN, 0, 0, 0, [UIntPtr]::Zero)
    [Win32R7In]::mouse_event($LEFTUP, 0, 0, 0, [UIntPtr]::Zero)
  }
  'rightclick' {
    Set-Position
    [Win32R7In]::mouse_event($RIGHTDOWN, 0, 0, 0, [UIntPtr]::Zero)
    Start-Sleep -Milliseconds 30
    [Win32R7In]::mouse_event($RIGHTUP, 0, 0, 0, [UIntPtr]::Zero)
  }
  'wheel' {
    Set-Position
    [Win32R7In]::mouse_event($WHEEL, 0, 0, $Delta, [UIntPtr]::Zero)
  }
  # 文本走剪贴板 + Ctrl+V：逐字符发 Unicode 需要正确的 INPUT 联合体，剪贴板这条路
  # 对中文、路径分隔符、下划线都一视同仁，也不会被输入法吃掉。
  'keys' {
    Set-Clipboard -Value $Text
    Start-Sleep -Milliseconds 80
    [Win32R7In]::keybd_event([byte]$VK['Ctrl'], 0, 0, [UIntPtr]::Zero)
    Invoke-Key 'V'
    [Win32R7In]::keybd_event([byte]$VK['Ctrl'], 0, $KEYUP, [UIntPtr]::Zero)
  }
  'key' {
    if ($Ctrl) {
      [Win32R7In]::keybd_event([byte]$VK['Ctrl'], 0, 0, [UIntPtr]::Zero)
      Invoke-Key $Key
      [Win32R7In]::keybd_event([byte]$VK['Ctrl'], 0, $KEYUP, [UIntPtr]::Zero)
    } else {
      Invoke-Key $Key
    }
  }
  'combo' {
    [Win32R7In]::keybd_event([byte]$VK['Ctrl'], 0, 0, [UIntPtr]::Zero)
    Invoke-Key $Key
    [Win32R7In]::keybd_event([byte]$VK['Ctrl'], 0, $KEYUP, [UIntPtr]::Zero)
  }
}

Start-Sleep -Milliseconds 350
Write-Output "action=$Action x=$X y=$Y text=$Text key=$Key"
