//go:build !linux

package linuxui

import "context"

// NotifyDesktopError 在非 Linux 平台为空操作，仅测试或交叉编译使用。
func NotifyDesktopError(context.Context, string, string) {}
