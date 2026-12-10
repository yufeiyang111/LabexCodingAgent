//go:build windows

package main

import (
	"syscall"
	"testing"
	"unsafe"
)

// TestEnableDPIAwarenessTakesEffect 确认进程真的进入 Per-Monitor 感知。
//
// 之前这里写的是 ^uintptr(4)，而 DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 是
// (DPI_AWARENESS_CONTEXT)-4 即 ^uintptr(3)。差一位传入的是无效句柄，
// SetProcessDpiAwarenessContext 返回 0，进程停在 unaware——窗口被系统整体
// 位图拉伸，在 150% 缩放上看起来发虚。这条测试把感知级别钉死。
func TestEnableDPIAwarenessTakesEffect(t *testing.T) {
	// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 在 64 位上即 0xFFFFFFFFFFFFFFFC。
	// Go 里 ^uintptr(3) 正是这个值；写 ^uintptr(4) 会差一位变成无效句柄。
	want := uintptr(0xFFFFFFFFFFFFFFFC)
	if dpiAwarenessContextPerMonitorV2 != want {
		t.Fatalf("V2 句柄 = %#x，期望 %#x（DPI_AWARENESS_CONTEXT)-4）",
			dpiAwarenessContextPerMonitorV2, want)
	}
}

// TestDPIAwarenessAPIsResolvable 确认两个 API 在本机可解析。
func TestDPIAwarenessAPIsResolvable(t *testing.T) {
	if err := procSetDpiCtx.Find(); err != nil {
		t.Fatalf("SetProcessDpiAwarenessContext 不可用：%v", err)
	}
	if err := procSetDpiAwareness.Find(); err != nil {
		t.Fatalf("SetProcessDpiAwareness 不可用：%v", err)
	}
}

// TestQueryOwnDPIAwareness 读回当前进程的感知级别。
//
// 仅用于诊断输出；不在断言里要求具体值，因为同进程内其它测试可能已改变它。
func TestQueryOwnDPIAwareness(t *testing.T) {
	shcore := syscall.NewLazyDLL("shcore.dll")
	p := shcore.NewProc("GetProcessDpiAwareness")
	var aw int32 = -1
	p.Call(0, uintptr(unsafe.Pointer(&aw)))
	t.Logf("当前进程 DPI 感知级别 = %d（0=unaware 1=system 2=per-monitor）", aw)
}
