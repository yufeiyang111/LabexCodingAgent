//go:build windows

package main

import (
	"embed"
	"syscall"
	"unsafe"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

// appIconAsset 是应用主图标（含 16/24/32/48/64/128/256 七帧），
// 由 scripts/build-desktop-icon.py 生成。
//
// 走运行时 WM_SETICON 而不是编译期 .rc 资源：后者需要 windres 之类的外部
// 资源编译器，构建环境里没有稳定可用的版本，运行时设置不需要任何额外工具。
//
//go:embed assets/labex.ico
var appIconAsset embed.FS

var (
	user32Icon          = syscall.NewLazyDLL("user32.dll")
	procSendMessageIcon = user32Icon.NewProc("SendMessageW")
	procCreateIconFrom2 = user32Icon.NewProc("CreateIconFromResourceEx")
)

const (
	wmSetIcon         = 0x0080
	iconSmall         = 0
	iconBig           = 1
	iconVersionShared = 0x00030000
)

// applyWindowIcon 给窗口设置大图标（任务栏/Alt+Tab）与小图标（标题栏）。
//
// 失败时静默返回：图标只是外观，缺失不该阻止窗口打开。
func applyWindowIcon(hwnd unsafe.Pointer) {
	data, err := appIconAsset.ReadFile("assets/labex.ico")
	if err != nil || len(data) < 6 {
		return
	}
	// 任务栏用 32px，标题栏用 16px；各取 .ico 里最接近的帧。
	for _, spec := range []struct {
		kind int
		size int
	}{{iconBig, 32}, {iconSmall, 16}} {
		frame := tray.PickIconFrame(data, spec.size)
		if frame == nil {
			continue
		}
		handle, _, _ := procCreateIconFrom2.Call(
			uintptr(unsafe.Pointer(&frame[0])),
			uintptr(len(frame)),
			1,
			iconVersionShared,
			uintptr(spec.size),
			uintptr(spec.size),
			0,
		)
		if handle == 0 {
			continue
		}
		procSendMessageIcon.Call(uintptr(hwnd), wmSetIcon, uintptr(spec.kind), handle)
	}
}
