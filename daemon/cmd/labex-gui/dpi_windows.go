//go:build windows

package main

import "syscall"

var (
	shcore              = syscall.NewLazyDLL("shcore.dll")
	user32Dpi           = syscall.NewLazyDLL("user32.dll")
	procSetDpiAwareness = shcore.NewProc("SetProcessDpiAwareness")
	procSetDpiCtx       = user32Dpi.NewProc("SetProcessDpiAwarenessContext")
)

const (
	// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2：窗口跨显示器移动时自动重算 DPI，
	// 子窗口也按各自显示器缩放。
	dpiAwarenessContextPerMonitorV2 = ^uintptr(4) // (DPI_AWARENESS_CONTEXT)-4
	processPerMonitorDpiAware       = 2
)

// enableDPIAwareness 在创建任何窗口前声明本进程感知真实 DPI。
//
// 不声明时 Windows 会把进程当成 96 DPI 的旧程序：窗口按逻辑尺寸布局，再整体
// 位图拉伸到物理像素。缩放 150% 的机器上文字和图标边缘都是插值出来的，看起来
// 整体发虚——换字体解决不了这个问题。
//
// 必须先于任何窗口与 GDI 调用执行，所以放在 main 的最开头。
// 调用失败不致命：退化到系统默认行为，只是画面不锐利。
func enableDPIAwareness() {
	if procSetDpiCtx.Find() == nil {
		if r, _, _ := procSetDpiCtx.Call(dpiAwarenessContextPerMonitorV2); r != 0 {
			return
		}
	}
	if procSetDpiAwareness.Find() == nil {
		procSetDpiAwareness.Call(processPerMonitorDpiAware)
	}
}
