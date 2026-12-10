//go:build !windows

package main

import (
	"os/exec"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
)

func detachProcess(cmd *exec.Cmd) {
	desktop.DetachProcess(cmd)
}
