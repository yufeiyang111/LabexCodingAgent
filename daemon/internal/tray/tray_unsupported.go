//go:build !windows && !linux

// 唯一职责（tray_unsupported.go）：对未支持平台（含 macOS）保持编译期与运行期显式 fail-closed。
package tray

import (
	"context"
	"fmt"
	"runtime"
)

// PlatformSupportsNativeTray 报告当前 OS 是否支持原生系统托盘。
func PlatformSupportsNativeTray() bool {
	return false
}

type unsupportedHost struct{}

// NewDefaultHost 返回不支持平台宿主占位。
func NewDefaultHost(bool) Host {
	return unsupportedHost{}
}

func newDefaultHost(openOnStart bool) Host {
	return NewDefaultHost(openOnStart)
}

func (unsupportedHost) Run(context.Context, *StateHub, *Controller) error {
	return fmt.Errorf("tray and local UI are not supported on %s; macOS support is deferred (NG-08)", runtime.GOOS)
}
