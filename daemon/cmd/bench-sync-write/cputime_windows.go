// 进程内 CPU time：把「我们的代码花了多少 CPU」与「机器被别的进程抢走多少」
// 分开。wall time 在共享机器上会从 897 ms 漂到 2,242 ms，CPU time 不会。
package main

import (
	"syscall"
	"time"
	"unsafe"
)

var (
	kernel32Proc         = syscall.NewLazyDLL("kernel32.dll")
	getProcessTimesProc  = kernel32Proc.NewProc("GetProcessTimes")
)

type processTimes struct {
	created, exited, kernel, user syscall.Filetime
}

// cpuTime 返回本进程自启动以来消耗的 user+kernel 时间。
func cpuTime() time.Duration {
	var t processTimes
	handle, err := syscall.GetCurrentProcess()
	if err != nil {
		return 0
	}
	r, _, _ := getProcessTimesProc.Call(
		uintptr(handle),
		uintptr(unsafe.Pointer(&t.created)),
		uintptr(unsafe.Pointer(&t.exited)),
		uintptr(unsafe.Pointer(&t.kernel)),
		uintptr(unsafe.Pointer(&t.user)),
	)
	if r == 0 {
		return 0
	}
	k := time.Duration(t.kernel.HighDateTime)<<32 | time.Duration(t.kernel.LowDateTime)
	u := time.Duration(t.user.HighDateTime)<<32 | time.Duration(t.user.LowDateTime)
	// FILETIME 单位是 100ns
	return (k + u) * 100 * time.Nanosecond
}
