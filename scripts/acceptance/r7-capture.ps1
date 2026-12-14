# 第七轮验收：截图（把目标窗口顶到最前再抓客户区）。
#
# 用法：powershell -File r7-capture.ps1 -Phase first|second -Shot <png> -TargetPid <pid>
#
# 为什么不是直接 CopyFromScreen：目标窗口可能被别的窗口盖住，
# CopyFromScreen 抓到的是遮挡物。这里先 SetWindowPos TOPMOST + 前台，
# 再按客户区抓——抓到的像素才是这个窗口自己的。

param(
  [Parameter(Mandatory = $true)][ValidateSet('first', 'second')][string]$Phase,
  [Parameter(Mandatory = $true)][string]$Shot,
  [Parameter(Mandatory = $true)][int]$TargetPid
)

$ErrorActionPreference = 'Stop'

Add-Type -AssemblyName System.Drawing
Add-Type -AssemblyName System.Windows.Forms

Add-Type @"
using System;
using System.Runtime.InteropServices;
public class Win32R7Cap {
  [DllImport("user32.dll")] public static extern bool SetProcessDpiAwarenessContext(IntPtr value);
  [DllImport("user32.dll")] public static extern bool SetForegroundWindow(IntPtr hWnd);
  [DllImport("user32.dll")] public static extern bool BringWindowToTop(IntPtr hWnd);
  [DllImport("user32.dll")] public static extern bool GetClientRect(IntPtr hWnd, out RECT rect);
  [DllImport("user32.dll")] public static extern bool ClientToScreen(IntPtr hWnd, ref POINT point);
  [DllImport("user32.dll")] public static extern bool ShowWindow(IntPtr hWnd, int cmd);
  [DllImport("user32.dll")] public static extern bool SetWindowPos(IntPtr hWnd, IntPtr after, int x, int y, int cx, int cy, uint flags);
  [DllImport("user32.dll")] public static extern IntPtr GetForegroundWindow();
  [DllImport("user32.dll")] public static extern uint GetWindowThreadProcessId(IntPtr hWnd, out uint pid);
  [DllImport("user32.dll")] public static extern bool AttachThreadInput(uint attach, uint attachTo, bool doAttach);
  [DllImport("kernel32.dll")] public static extern uint GetCurrentThreadId();
  [StructLayout(LayoutKind.Sequential)] public struct RECT { public int Left, Top, Right, Bottom; }
  [StructLayout(LayoutKind.Sequential)] public struct POINT { public int X, Y; }
}
"@

try { [Win32R7Cap]::SetProcessDpiAwarenessContext([IntPtr](-4)) | Out-Null } catch { }

$HWND_TOPMOST = [IntPtr](-1)
$HWND_NOTOPMOST = [IntPtr](-2)
$SWP_NOMOVE = 0x0002
$SWP_NOSIZE = 0x0001
$SWP_SHOWWINDOW = 0x0040

$proc = Get-Process -Id $TargetPid -ErrorAction Stop
$proc.Refresh()
$hwnd = $proc.MainWindowHandle
if ($hwnd -eq [IntPtr]::Zero) { throw "进程 $TargetPid 还没有主窗口" }

[Win32R7Cap]::ShowWindow($hwnd, 9) | Out-Null
[Win32R7Cap]::SetWindowPos($hwnd, $HWND_TOPMOST, 0, 0, 0, 0, $SWP_NOMOVE -bor $SWP_NOSIZE -bor $SWP_SHOWWINDOW) | Out-Null
# 前台焦点会跨线程抢：把自己的线程输入接上去，SetForegroundWindow 才不返回 false。
$fg = [Win32R7Cap]::GetForegroundWindow()
$fgPid = 0
$fgThread = [Win32R7Cap]::GetWindowThreadProcessId($fg, [ref]$fgPid)
$myThread = [Win32R7Cap]::GetCurrentThreadId()
[Win32R7Cap]::AttachThreadInput($myThread, $fgThread, $true) | Out-Null
[Win32R7Cap]::BringWindowToTop($hwnd) | Out-Null
[Win32R7Cap]::SetForegroundWindow($hwnd) | Out-Null
[Win32R7Cap]::AttachThreadInput($myThread, $fgThread, $false) | Out-Null
Start-Sleep -Milliseconds 1000

$rect = New-Object Win32R7Cap+RECT
[Win32R7Cap]::GetClientRect($hwnd, [ref]$rect) | Out-Null
$origin = New-Object Win32R7Cap+POINT
[Win32R7Cap]::ClientToScreen($hwnd, [ref]$origin) | Out-Null
$width = $rect.Right - $rect.Left
$height = $rect.Bottom - $rect.Top
if ($width -le 0 -or $height -le 0) { throw "客户区尺寸异常：${width}x${height}" }

$bitmap = New-Object System.Drawing.Bitmap $width, $height
$graphics = [System.Drawing.Graphics]::FromImage($bitmap)
$graphics.CopyFromScreen($origin.X, $origin.Y, 0, 0, (New-Object System.Drawing.Size $width, $height))
$dir = Split-Path -Parent $Shot
if ($dir -and -not (Test-Path $dir)) { New-Item -ItemType Directory -Path $dir -Force | Out-Null }
$bitmap.Save($Shot, [System.Drawing.Imaging.ImageFormat]::Png)
$graphics.Dispose()
$bitmap.Dispose()

# 抓完取消置顶：一直 TOPMOST 会盖住用户自己的窗口。
[Win32R7Cap]::SetWindowPos($hwnd, $HWND_NOTOPMOST, 0, 0, 0, 0, $SWP_NOMOVE -bor $SWP_NOSIZE) | Out-Null

Write-Output "phase=$Phase pid=$TargetPid size=${width}x${height} shot=$Shot"
