package main

import (
	"errors"
	"fmt"
	"os"
)

type guiMode int

const (
	guiModeLauncher guiMode = iota
	guiModeHost
	guiModeInstallRuntime
)

func parseGUIMode(args []string) (guiMode, error) {
	switch len(args) {
	case 0:
		return guiModeLauncher, nil
	case 1:
		switch args[0] {
		case "--host":
			return guiModeHost, nil
		case "--install-runtime":
			return guiModeInstallRuntime, nil
		}
	}
	return guiModeLauncher, errors.New("labex-gui 仅支持无参数启动，或由内部调用传入 --host / --install-runtime")
}

func main() {
	// 必须在创建任何窗口之前声明 DPI 感知，否则整窗被系统位图放大。
	enableDPIAwareness()

	mode, err := parseGUIMode(os.Args[1:])
	if err != nil {
		reportFatalStartupError(err)
		os.Exit(2)
	}
	if err := runGUIMode(mode); err != nil {
		if mode != guiModeHost {
			fmt.Fprintln(os.Stderr, err.Error())
		}
		os.Exit(1)
	}
}
