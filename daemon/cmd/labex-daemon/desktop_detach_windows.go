//go:build windows

package main

import (
	"os/exec"
	"syscall"
)

// detachProcess 让子进程脱离 launcher 的控制台：launcher 退出或收到 Ctrl+C 时
// 不会连带结束刚启动的 desktop-service。
func detachProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP | detachProcessFlag,
	}
}

// detachProcessFlag 让子进程不继承父进程的控制台窗口。
const detachProcessFlag = 0x00000008 // DETACHED_PROCESS
