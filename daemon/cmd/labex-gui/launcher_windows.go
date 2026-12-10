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
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
)

func runGUIMode(mode guiMode) error {
	switch mode {
	case guiModeHost:
		return runHost()
	case guiModeInstallRuntime:
		err := ensureWebView2RuntimeInteractive(context.Background())
		if err != nil && !errors.Is(err, errRuntimeInstallCancelled) {
			showGUIErrorBox("LabexAgent", err.Error())
		}
		return err
	default:
		return runLauncher()
	}
}

func runLauncher() error {
	if err := ensureWebView2RuntimeInteractive(context.Background()); err != nil {
		if !errors.Is(err, errRuntimeInstallCancelled) {
			showGUIErrorBox("LabexAgent", err.Error())
		}
		return err
	}
	daemonExe, err := resolveDaemonExecutable()
	if err != nil {
		showGUIErrorBox("LabexAgent", err.Error())
		return err
	}
	stateDir := device.DefaultStateDir()
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		err = fmt.Errorf("创建状态目录失败：%w", err)
		showGUIErrorBox("LabexAgent", err.Error())
		return err
	}

	launcher := &desktop.Launcher{
		Executable: daemonExe,
		// 显式把状态目录传给 service：安装器可以让用户把数据放到别处，
		// 这里解析出的路径必须和 launcher 自己用的完全一致，否则两边会各自
		// 推导出不同的 IPC 管道名与 runtime 锁，表现为「开了第二个实例」。
		ServiceArgs:       []string{"desktop-service", "--state-dir", stateDir},
		StateDir:          stateDir,
		OpenWindowTimeout: desktop.DefaultOpenWindowTimeout,
	}
	if err := launcher.Run(); err != nil {
		showGUIErrorBox("LabexAgent", "无法打开 LabexAgent 状态窗口：\n"+err.Error())
		return err
	}
	return nil
}

func resolveDaemonExecutable() (string, error) {
	if override := strings.TrimSpace(os.Getenv("LABEX_DAEMON_EXECUTABLE")); override != "" {
		info, err := os.Stat(override)
		if err != nil || info.IsDir() {
			return "", fmt.Errorf("未找到指定的 labex-daemon 可执行文件：%s", override)
		}
		return override, nil
	}
	selfExe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("无法定位当前程序目录以启动后台服务：%w", err)
	}
	candidate := filepath.Join(filepath.Dir(selfExe), "labex-daemon.exe")
	info, err := os.Stat(candidate)
	if err != nil || info.IsDir() {
		return "", fmt.Errorf("未找到后台服务程序 labex-daemon.exe（预期路径：%s）", candidate)
	}
	return candidate, nil
}
