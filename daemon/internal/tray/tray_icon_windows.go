//go:build windows

// 唯一职责（tray_icon_windows.go）：定义 Win32 托盘结构体并纯 Go 生成状态着色托盘图标。
package tray

import (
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

// buildTrayIconDIB 构造 16x16 32bpp DIB 资源字节，用于在无外部 .ico 文件时创建品牌托盘图标。
func buildTrayIconDIB(connectionState string) []byte {
	const size = 16
	const headerBytes = 40
	const xorBytes = size * size * 4
	const andBytes = size * 4

	buf := make([]byte, headerBytes+xorBytes+andBytes)
	binary.LittleEndian.PutUint32(buf[0:4], headerBytes)
	binary.LittleEndian.PutUint32(buf[4:8], uint32(size))
	binary.LittleEndian.PutUint32(buf[8:12], uint32(size*2))
	binary.LittleEndian.PutUint16(buf[12:14], 1)
	binary.LittleEndian.PutUint16(buf[14:16], 32)
	binary.LittleEndian.PutUint32(buf[20:24], xorBytes)

	accent := [4]byte{0x4f, 0x46, 0xe5, 0xff} // --theme-accent #4f46e5
	white := [4]byte{0xff, 0xff, 0xff, 0xff}
	dot := trayStatusColorRGBA(connectionState)

	setPixel := func(x, y int, rgba [4]byte) {
		if x < 0 || x >= size || y < 0 || y >= size {
			return
		}
		// DIB 存储为自底向上且像素顺序为 BGRA。
		row := size - 1 - y
		off := headerBytes + (row*size+x)*4
		buf[off+0] = rgba[2]
		buf[off+1] = rgba[1]
		buf[off+2] = rgba[0]
		buf[off+3] = rgba[3]
	}

	for y := 1; y <= 14; y++ {
		for x := 1; x <= 14; x++ {
			if (x == 1 || x == 14) && (y == 1 || y == 14) {
				continue
			}
			setPixel(x, y, accent)
		}
	}
	// 绘制简洁 "L" 标志
	for y := 4; y <= 10; y++ {
		setPixel(5, y, white)
		setPixel(6, y, white)
	}
	for x := 5; x <= 10; x++ {
		setPixel(x, 10, white)
		setPixel(x, 11, white)
	}
	// 右下角 5x5 状态指示点（外描白边保证辨识度）
	for y := 10; y <= 15; y++ {
		for x := 10; x <= 15; x++ {
			if (x == 10 || x == 15) && (y == 10 || y == 15) {
				continue
			}
			if x >= 11 && x <= 14 && y >= 11 && y <= 14 {
				setPixel(x, y, dot)
			} else {
				setPixel(x, y, white)
			}
		}
	}
	return buf
}

func createTrayIconHandle(connectionState string) (hIcon uintptr, owned bool) {
	dib := buildTrayIconDIB(connectionState)
	r, _, _ := procCreateIconFromResEx.Call(
		uintptr(unsafe.Pointer(&dib[0])),
		uintptr(len(dib)),
		1,
		iconVersion,
		16,
		16,
		0,
	)
	if r != 0 {
		return r, true
	}
	fallback, _, _ := procLoadIconW.Call(0, idiApplication)
	return fallback, false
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
