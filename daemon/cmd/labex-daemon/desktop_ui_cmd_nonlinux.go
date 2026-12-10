//go:build !linux

package main

import (
	"fmt"
	"runtime"
)

func runDesktopUI([]string) error {
	return fmt.Errorf("desktop-ui 仅支持 Linux（当前系统：%s）；Windows 请通过 labex-gui.exe 启动窗口", runtime.GOOS)
}
