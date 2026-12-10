//go:build windows

package tray

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

var procMessageBoxW = user32.NewProc("MessageBoxW")

const (
	mbOK           = 0x00000000
	mbYesNo        = 0x00000004
	mbIconError    = 0x00000010
	mbIconWarning  = 0x00000030
	mbSetForegound = 0x00010000
	idYes          = 6
)

func (h *windowsHost) openDashboardAsync() {
	ctrl := h.ctrl
	if ctrl == nil {
		return
	}
	go func() {
		if err := ctrl.HandleMenuAction(MenuItem{Action: ActionOpenDashboard, Enabled: true}); err != nil {
			fmt.Fprintf(os.Stderr, "[tray] 打开状态面板失败：%v\n", err)
			reportTrayDashboardError(err)
		}
	}()
}

func reportTrayDashboardError(err error) {
	if err == nil {
		return
	}
	msg := err.Error()
	if strings.Contains(msg, "runtime_missing") {
		if guiExe, ok := findInstalledGUIExecutable(); ok {
			titlePtr, _ := syscall.UTF16PtrFromString("LabexAgent — 缺少 WebView2 Runtime")
			bodyPtr, _ := syscall.UTF16PtrFromString("无法打开状态窗口，未检测到 Microsoft Edge WebView2 Runtime。\n\n是否现在运行安装向导？")
			res, _, _ := procMessageBoxW.Call(0, uintptr(unsafe.Pointer(bodyPtr)), uintptr(unsafe.Pointer(titlePtr)), mbYesNo|mbIconWarning|mbSetForegound)
			if res == idYes {
				_ = startDetached(exec.Command(guiExe, "--install-runtime"))
			}
			return
		}
	}
	titlePtr, _ := syscall.UTF16PtrFromString("LabexAgent")
	bodyPtr, _ := syscall.UTF16PtrFromString("无法打开状态面板：\n" + msg)
	_, _, _ = procMessageBoxW.Call(0, uintptr(unsafe.Pointer(bodyPtr)), uintptr(unsafe.Pointer(titlePtr)), mbOK|mbIconError|mbSetForegound)
}

func findInstalledGUIExecutable() (string, bool) {
	if configured := strings.TrimSpace(os.Getenv("LABEX_GUI_EXECUTABLE")); configured != "" {
		if info, err := os.Stat(configured); err == nil && !info.IsDir() {
			return configured, true
		}
		return "", false
	}
	self, err := os.Executable()
	if err != nil {
		return "", false
	}
	candidate := filepath.Join(filepath.Dir(self), "labex-gui.exe")
	info, err := os.Stat(candidate)
	return candidate, err == nil && !info.IsDir()
}
