//go:build windows

// 唯一职责（tray_icon_windows.go）：定义 Win32 托盘结构体并纯 Go 生成状态着色托盘图标。
package tray

import (
	"embed"
	"encoding/binary"
	"syscall"
	"unsafe"
)

const (
	wsOverlapped = 0x00000000
	csHRedraw    = 0x0002
	csVRedraw    = 0x0001

	wmNull          = 0x0000
	wmDestroy       = 0x0002
	wmNCDestroy     = 0x0082
	wmLButtonUp     = 0x0202
	wmLButtonDblClk = 0x0203
	wmRButtonUp     = 0x0205
	wmContextMenu   = 0x007B
	wmApp           = 0x8000
	wmTrayCallback  = wmApp + 1
	wmTrayRefresh   = wmApp + 2
	wmTrayQuit      = wmApp + 3

	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004

	mfString    = 0x00000000
	mfEnabled   = 0x00000000
	mfGrayed    = 0x00000001
	mfDisabled  = 0x00000002
	mfPopup     = 0x00000010
	mfSeparator = 0x00000800

	tpmLeftAlign   = 0x0000
	tpmRightButton = 0x0002
	tpmBottomAlign = 0x0020
	tpmReturnCmd   = 0x0100

	idiApplication = 32512
	iconVersion    = 0x00030000
)

type guid struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

type wndClassExW struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       uintptr
}

type winPoint struct {
	X int32
	Y int32
}

type winMsg struct {
	HWnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      winPoint
}

type notifyIconDataW struct {
	CbSize           uint32
	HWnd             uintptr
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            uintptr
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UTimeoutOrVer    uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         guid
	HBalloonIcon     uintptr
}

// trayStatusColorRGBA 返回与 frontend/src/styles/theme.scss 一致的状态点色值（R,G,B,A）。
func trayStatusColorRGBA(connectionState string) [4]byte {
	switch connectionState {
	case "connected":
		return [4]byte{0x10, 0xb9, 0x81, 0xff} // --theme-success
	case "pending", "retry":
		return [4]byte{0xd9, 0x77, 0x06, 0xff} // --theme-warning
	case "revoked", "protocol", "error":
		return [4]byte{0xdc, 0x3f, 0x4d, 0xff} // --theme-danger
	default:
		return [4]byte{0x8c, 0x96, 0xa8, 0xff} // --theme-text-muted
	}
}


// trayIconAssets 是预渲染的托盘图标，由 scripts/build-desktop-icon.py 生成。
//
// 每个文件含 16/20/24/32 四帧，都是超采样后缩小的结果。手绘 16px DIB 做不出
// 可读的立方体（2:1 斜率需要至少 12 行高度，栅格化后侧面读成梯形），
// 所以形状统一由 Python 脚本渲染，Go 侧只负责按 DPI 选帧。
//
//go:embed assets/tray-default.ico assets/tray-connected.ico assets/tray-pending.ico assets/tray-error.ico
var trayIconAssets embed.FS

// trayIconForState 返回连接状态对应的 .ico 字节。
func trayIconForState(connectionState string) []byte {
	name := "assets/tray-default.ico"
	switch connectionState {
	case "connected":
		name = "assets/tray-connected.ico"
	case "pending", "retry":
		name = "assets/tray-pending.ico"
	case "revoked", "protocol", "error":
		name = "assets/tray-error.ico"
	}
	data, err := trayIconAssets.ReadFile(name)
	if err != nil {
		return nil
	}
	return data
}

// createTrayIconHandle 返回托盘图标句柄。
//
// 从嵌入的 .ico 里按当前 DPI 挑最接近的一帧，再用 CreateIconFromResourceEx 建句柄。
// 直接用 16px 那帧的话，高分屏托盘会拿到被系统放大的模糊图。
func createTrayIconHandle(connectionState string) (hIcon uintptr, owned bool) {
	data := trayIconForState(connectionState)
	want := trayIconPixelSize()
	if frame := PickIconFrame(data, want); frame != nil {
		r, _, _ := procCreateIconFromResEx.Call(
			uintptr(unsafe.Pointer(&frame[0])),
			uintptr(len(frame)),
			1,
			iconVersion,
			uintptr(want),
			uintptr(want),
			0,
		)
		if r != 0 {
			return r, true
		}
	}
	fallback, _, _ := procLoadIconW.Call(0, idiApplication)
	return fallback, false
}

// PickIconFrame 从 .ico 字节里取出尺寸最接近 want 的那一帧图像数据。
//
// .ico 的目录结构：6 字节头（保留、类型、帧数），随后每帧 16 字节目录项，
// 末尾是各帧的图像数据。目录项里的尺寸为 0 表示 256px。
//
// 导出给 labex-gui 复用：窗口图标与托盘图标走同一份 .ico 解析。
func PickIconFrame(data []byte, want int) []byte {
	if len(data) < 6 {
		return nil
	}
	count := int(binary.LittleEndian.Uint16(data[4:6]))
	if count <= 0 || len(data) < 6+count*16 {
		return nil
	}
	bestSize, bestOffset, bestLength := -1, 0, 0
	for i := 0; i < count; i++ {
		entry := data[6+i*16 : 6+(i+1)*16]
		width := int(entry[0])
		if width == 0 {
			width = 256
		}
		offset := int(binary.LittleEndian.Uint32(entry[12:16]))
		length := int(binary.LittleEndian.Uint32(entry[8:12]))
		if offset < 0 || length <= 0 || offset+length > len(data) {
			continue
		}
		// 优先取不小于目标的最小帧；都小于目标时取最大的那一帧。
		better := bestSize < 0
		if !better {
			if width >= want && (bestSize < want || width < bestSize) {
				better = true
			} else if width < want && bestSize < want && width > bestSize {
				better = true
			}
		}
		if better {
			bestSize, bestOffset, bestLength = width, offset, length
		}
	}
	if bestSize < 0 {
		return nil
	}
	return data[bestOffset : bestOffset+bestLength]
}

// trayIconPixelSize 按系统 DPI 返回托盘图标应有的像素尺寸。
func trayIconPixelSize() int {
	dpi, _, _ := procGetDpiForSystem.Call()
	if dpi == 0 {
		return 16
	}
	size := int(dpi) * 16 / 96
	if size < 16 {
		return 16
	}
	if size > 32 {
		return 32
	}
	return size
}

func writeUTF16Fixed(dst []uint16, src string) {
	encoded, err := syscall.UTF16FromString(src)
	if err != nil {
		return
	}
	n := copy(dst, encoded)
	if len(dst) > 0 && n == len(dst) {
		dst[len(dst)-1] = 0
	}
}
