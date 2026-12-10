//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/jchv/go-webview2/webviewloader"
)

const (
	evergreenDownloadURL      = "https://go.microsoft.com/fwlink/p/?LinkId=2124703"
	evergreenBootstrapperName = "MicrosoftEdgeWebview2Setup.exe"
	createNoWindowFlag        = 0x08000000
)

var errRuntimeInstallCancelled = errors.New("已取消安装 Microsoft Edge WebView2 Runtime")

type runtimePromptUI interface {
	RunInstallSession(ctx context.Context, runAttempt func(context.Context) error) error
}

type runtimeDependencies struct {
	getInstalledVersion func() (string, error)
	bootstrapperPath    func() (string, error)
	runBootstrapper     func(ctx context.Context, exePath string) error
}

func defaultRuntimeDependencies() runtimeDependencies {
	return runtimeDependencies{
		getInstalledVersion: webviewloader.GetInstalledVersion,
		bootstrapperPath:    evergreenBootstrapperPath,
		runBootstrapper:     runBootstrapperCommand,
	}
}

func ensureWebView2RuntimeInteractive(ctx context.Context) error {
	return ensureWebView2Runtime(ctx, defaultRuntimeDependencies(), win32RuntimePrompt{})
}

func ensureWebView2Runtime(ctx context.Context, deps runtimeDependencies, prompt runtimePromptUI) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if deps.getInstalledVersion == nil {
		deps.getInstalledVersion = webviewloader.GetInstalledVersion
	}
	ver, err := deps.getInstalledVersion()
	if err == nil && strings.TrimSpace(ver) != "" {
		return nil
	}
	if prompt == nil {
		return errors.New("未检测到 Microsoft Edge WebView2 Runtime")
	}
	return prompt.RunInstallSession(ctx, func(attemptCtx context.Context) error {
		return runRuntimeInstallAttempt(attemptCtx, deps)
	})
}

func runRuntimeInstallAttempt(ctx context.Context, deps runtimeDependencies) error {
	if deps.getInstalledVersion != nil {
		if ver, err := deps.getInstalledVersion(); err == nil && strings.TrimSpace(ver) != "" {
			return nil
		}
	}
	if deps.bootstrapperPath == nil {
		return fmt.Errorf("未配置 Evergreen 安装程序路径；请从微软官网下载：%s", evergreenDownloadURL)
	}
	exePath, err := deps.bootstrapperPath()
	if err != nil {
		return fmt.Errorf("%w；可从微软官网下载 Evergreen 安装程序：%s", err, evergreenDownloadURL)
	}
	if deps.runBootstrapper == nil {
		return errors.New("未配置 Evergreen 安装执行器")
	}
	if err := deps.runBootstrapper(ctx, exePath); err != nil {
		if ctx.Err() != nil {
			return errRuntimeInstallCancelled
		}
		return fmt.Errorf("WebView2 Runtime 安装失败（%v）；可点击重试或从微软官网下载：%s", err, evergreenDownloadURL)
	}
	if deps.getInstalledVersion == nil {
		return errors.New("无法重新检查 WebView2 Runtime 版本")
	}
	ver, err := deps.getInstalledVersion()
	if err != nil {
		return fmt.Errorf("安装后检测 WebView2 Runtime 失败：%w", err)
	}
	if strings.TrimSpace(ver) == "" {
		return fmt.Errorf("安装程序已结束，但系统仍未检测到 WebView2 Runtime；请重试或从微软官网下载安装：%s", evergreenDownloadURL)
	}
	return nil
}

func evergreenBootstrapperPath() (string, error) {
	if override := strings.TrimSpace(os.Getenv("LABEX_WEBVIEW2_BOOTSTRAPPER")); override != "" {
		info, err := os.Stat(override)
		if err != nil || info.IsDir() {
			return "", fmt.Errorf("未找到指定的 WebView2 安装程序：%s", override)
		}
		return override, nil
	}
	selfExe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("无法定位当前程序目录以查找 %s：%w", evergreenBootstrapperName, err)
	}
	candidate := filepath.Join(filepath.Dir(selfExe), evergreenBootstrapperName)
	info, err := os.Stat(candidate)
	if err != nil || info.IsDir() {
		return "", fmt.Errorf("未在安装目录找到 %s（预期路径：%s）", evergreenBootstrapperName, candidate)
	}
	return candidate, nil
}

func runBootstrapperCommand(ctx context.Context, exePath string) error {
	cmd := exec.CommandContext(ctx, exePath, "/silent", "/install")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindowFlag}
	return cmd.Run()
}
