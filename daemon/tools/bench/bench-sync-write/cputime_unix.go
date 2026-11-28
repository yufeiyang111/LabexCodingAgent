//go:build !windows

package main

import (
	"syscall"
	"time"
)

// cpuTime 返回本进程自启动以来消耗的 user+sys 时间。
func cpuTime() time.Duration {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		return 0
	}
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
}
