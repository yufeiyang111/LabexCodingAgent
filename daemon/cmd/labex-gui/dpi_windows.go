//go:build windows

package main

import "syscall"

var (
	shcore              = syscall.NewLazyDLL("shcore.dll")
	user32Dpi           = syscall.NewLazyDLL("user32.dll")
	procSetDpiAwareness = shcore.NewProc("SetProcessDpiAwareness")
	procSetDpiCtx       = user32Dpi.NewProc("SetProcessDpiAwarenessContext")
	procGetDpiForSystem = user32Dpi.NewProc("GetDpiForSystem")
)

const (
	// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 是 (DPI_AWARENESS_CONTEXT)-4，
	// 在 64 位上即 0xFFFFFFFFFFFFFFFC。Go 里要写 ^uintptr(3)：
	// ^n 等于 -(n+1)，写 ^uintptr(4) 会得到 0xFFFFFFFFFFFFFFFB，是无效句柄。
	dpiAwarenessContextPerMonitorV2 = ^uintptr(3)
	processPerMonitorDpiAware       = 2
)

// dpiScaleFactor 返回当前系统缩放倍数（96 DPI 为 1.0）。
//
// 必须在本进程已声明 DPI 感知后调用：unaware 进程读到的恒是 96，
// 换算结果会退回 1.0，窗口在高分屏上被算小。
func dpiScaleFactor() float64 {
	if procGetDpiForSystem.Find() != nil {
		return 1
	}
	dpi, _, _ := procGetDpiForSystem.Call()
	if dpi == 0 {
		return 1
	}
	return float64(dpi) / 96.0
}

// enableDPIAwareness 在创建任何窗口前声明本进程感知真实 DPI。
//
// 不声明时 Windows 会把进程当成 96 DPI 的旧程序：窗口按逻辑尺寸布局，再整体
// 位图拉伸到物理像素。缩放 150% 的机器上文字和图标边缘都是插值出来的，看起来
// 整体发虚——换字体解决不了这个问题。
//
// 必须先于任何窗口与 GDI 调用执行，所以放在 main 的最开头。
// 两个调用都失败时不致命：退化到系统默认行为，只是画面不锐利。
func enableDPIAwareness() {
	if procSetDpiCtx.Find() == nil {
		if r, _, _ := procSetDpiCtx.Call(dpiAwarenessContextPerMonitorV2); r != 0 {
			return
		}
	}
	// SetProcessDpiAwarenessContext 在旧系统上不存在或已声明过感知状态时返回 0，
	// 此时退回 Win 8.1 的 SetProcessDpiAwareness。
	if procSetDpiAwareness.Find() == nil {
		procSetDpiAwareness.Call(processPerMonitorDpiAware)
	}
}
