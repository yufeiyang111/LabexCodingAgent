//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
)

type windowsUIHostProcessFactory struct {
	executable string
	hostArgs   []string
}

func newPlatformUIHostProcessFactory() uiHostProcessFactory {
	return &windowsUIHostProcessFactory{executable: uiHostExecutablePath()}
}

func uiHostExecutablePath() string {
	if configured := strings.TrimSpace(os.Getenv("LABEX_GUI_EXECUTABLE")); configured != "" {
		return configured
	}
	exe, err := os.Executable()
	if err != nil {
		return "labex-gui.exe"
	}
	return filepath.Join(filepath.Dir(exe), "labex-gui.exe")
}

func uiHostBinaryAvailable() bool {
	path := uiHostExecutablePath()
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func (f *windowsUIHostProcessFactory) Start(ctx context.Context) (uiHostProcess, error) {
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
		args = []string{"--host"}
	}
	return startPipeUIHostProcess(ctx, pipeUIHostConfig{
		executable: f.executable,
		args:       args,
	})
}
