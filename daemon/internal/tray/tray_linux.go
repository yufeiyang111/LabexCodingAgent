//go:build linux

// 唯一职责（tray_linux.go）：提供 Linux 平台下的无原生托盘宿主（仅本地只读 UI + 可选浏览器打开）。
package tray

import (
	"context"
	"fmt"
	"os"
)

// PlatformSupportsNativeTray 报告当前 OS 是否实现原生系统托盘图标（Linux 按 CGO_ENABLED=0 口径为 false）。
func PlatformSupportsNativeTray() bool {
	return false
}

type linuxHost struct {
	openOnStart bool
}

// NewDefaultHost 返回当前平台的默认托盘/本地 UI 宿主。
func NewDefaultHost(openOnStart bool) Host {
	return &linuxHost{openOnStart: openOnStart}
}

func newDefaultHost(openOnStart bool) Host {
	return NewDefaultHost(openOnStart)
}

func (h *linuxHost) Run(ctx context.Context, hub *StateHub, ctrl *Controller) error {
	snap := hub.Snapshot()
	fmt.Printf("本地状态面板（Linux 无原生系统托盘，仅本地只读 UI）：%s\n", snap.DashboardURL)
	if h.openOnStart && snap.DashboardURL != "" {
		if hasLinuxGraphicalSession() {
			if err := ctrl.launcher.OpenURL(snap.DashboardURL); err != nil {
				fmt.Fprintf(os.Stderr, "提示：自动打开浏览器失败（请手动访问上述地址）：%v\n", err)
			}
		} else {
			fmt.Println("提示：未检测到图形会话（DISPLAY/WAYLAND_DISPLAY），请按需手动访问本地状态面板。")
		}
	}
	<-ctx.Done()
	return nil
}

func hasLinuxGraphicalSession() bool {
	return os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != ""
}
