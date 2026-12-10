//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
)

type linuxUIHostProcessFactory struct {
	executable string
	hostArgs   []string
}

func newPlatformUIHostProcessFactory() uiHostProcessFactory {
	return &linuxUIHostProcessFactory{executable: linuxUIHostExecutablePath()}
}

func linuxUIHostExecutablePath() string {
	if configured := strings.TrimSpace(os.Getenv("LABEX_LINUX_UI_HOST_EXECUTABLE")); configured != "" {
		return configured
	}
	exe, err := os.Executable()
	if err != nil {
		return os.Args[0]
	}
	return exe
}

func uiHostBinaryAvailable() bool {
	path := linuxUIHostExecutablePath()
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func (f *linuxUIHostProcessFactory) Start(ctx context.Context) (uiHostProcess, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if f.executable == "" {
		return nil, desktop.ErrWindowHostUnavailable
	}
	info, err := os.Stat(f.executable)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w（未找到 %s）", desktop.ErrWindowHostUnavailable, f.executable)
		}
		return nil, err
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%w（宿主路径不是可执行文件：%s）", desktop.ErrWindowHostUnavailable, f.executable)
	}

	args := f.hostArgs
	if args == nil {
		args = []string{"desktop-ui"}
	}
	return startPipeUIHostProcess(ctx, pipeUIHostConfig{
		executable: f.executable,
		args:       args,
		forceKill: func(cmd *exec.Cmd) {
			if cmd != nil && cmd.Process != nil && cmd.Process.Pid > 0 {
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
				_ = cmd.Process.Kill()
			}
		},
	})
}
