//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

// detachProcess 让子进程进入独立会话：launcher 退出或收到 Ctrl+C 时不会连带
// 结束刚启动的 desktop-service。
func detachProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
