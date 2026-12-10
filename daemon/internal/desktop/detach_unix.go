//go:build !windows

package desktop

import (
	"os/exec"
	"syscall"
)

// DetachProcess 让子进程进入独立会话，避免父启动器退出连带结束后台进程。
func DetachProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
