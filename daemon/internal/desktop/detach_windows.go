//go:build windows

package desktop

import (
	"os/exec"
	"syscall"
)

const detachedProcessFlag = 0x00000008 // DETACHED_PROCESS

// DetachProcess 让子进程脱离调用方控制台，避免父启动器退出连带结束后台进程。
func DetachProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP | detachedProcessFlag,
	}
}
