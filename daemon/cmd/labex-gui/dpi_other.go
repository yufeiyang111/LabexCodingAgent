//go:build !windows

package main

// enableDPIAwareness 在非 Windows 平台是空操作：Linux 的 Chromium 宿主由
// Wayland/X11 合成器处理缩放，不需要进程自行声明。
func enableDPIAwareness() {}
