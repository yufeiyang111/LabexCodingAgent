//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

var (
	guiUser32   = syscall.NewLazyDLL("user32.dll")
	guiKernel32 = syscall.NewLazyDLL("kernel32.dll")
	guiGdi32    = syscall.NewLazyDLL("gdi32.dll")

	procGetModuleHandleW    = guiKernel32.NewProc("GetModuleHandleW")
	procGetCurrentThreadID  = guiKernel32.NewProc("GetCurrentThreadId")
	procRegisterClassExW    = guiUser32.NewProc("RegisterClassExW")
	procCreateWindowExW     = guiUser32.NewProc("CreateWindowExW")
	procDestroyWindow       = guiUser32.NewProc("DestroyWindow")
	procDefWindowProcW      = guiUser32.NewProc("DefWindowProcW")
	procPostMessageW        = guiUser32.NewProc("PostMessageW")
	procGetMessageW         = guiUser32.NewProc("GetMessageW")
	procTranslateMessage    = guiUser32.NewProc("TranslateMessage")
	procDispatchMessageW    = guiUser32.NewProc("DispatchMessageW")
	procPostQuitMessage     = guiUser32.NewProc("PostQuitMessage")
	procShowWindow          = guiUser32.NewProc("ShowWindow")
	procUpdateWindow        = guiUser32.NewProc("UpdateWindow")
	procSetWindowTextW      = guiUser32.NewProc("SetWindowTextW")
	procEnableWindow        = guiUser32.NewProc("EnableWindow")
	procMessageBoxW         = guiUser32.NewProc("MessageBoxW")
	procGetSystemMetrics    = guiUser32.NewProc("GetSystemMetrics")
	procGetStockObject      = guiGdi32.NewProc("GetStockObject")
	procSendMessageW        = guiUser32.NewProc("SendMessageW")
	procSetForegroundWindow = guiUser32.NewProc("SetForegroundWindow")
)

const (
	rtClassName        = "LabexRuntimeSetupDialog"
	rtIDRetry          = 1001
	rtIDClose          = 1002
	rtWMAppInstallDone = 0x8001

	rtWSOverlapped   = 0x00000000
	rtWSCaption      = 0x00C00000
	rtWSSysMenu      = 0x00080000
	rtWSMinimizeBox  = 0x00020000
	rtWSChild        = 0x40000000
	rtWSVisible      = 0x10000000
	rtWSTabStop      = 0x00010000
	rtBSDefPushBtn   = 0x00000001
	rtBSPushBtn      = 0x00000000
	rtSWShow         = 5
	rtWMCreate       = 0x0001
	rtWMDestroy      = 0x0002
	rtWMClose        = 0x0010
	rtWMSetFont      = 0x0030
	rtWMCommand      = 0x0111
	rtBMClickMask    = 0xFFFF
	rtColorWindow    = 5 + 1
	rtDefaultGUIFont = 17
	rtSMCXScreen     = 0
	rtSMCYScreen     = 1
	rtMBOK           = 0x00000000
	rtMBIconError    = 0x00000010
)

type rtPoint struct{ X, Y int32 }

type rtMsg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      rtPoint
}

type rtWndClassExW struct {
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

type win32RuntimePrompt struct{}

type runtimeInstallDialog struct {
	parentCtx  context.Context
	runAttempt func(context.Context) error

	hwnd       uintptr
	labelHwnd  uintptr
	retryHwnd  uintptr
	closeHwnd  uintptr
	mu         sync.Mutex
	installing bool
	cancelled  bool
	attemptCnl context.CancelFunc
	lastErr    error
	wg         sync.WaitGroup
}

var (
	rtClassOnce sync.Once
	rtClassErr  error
	rtCB        = syscall.NewCallback(runtimeDialogWndProc)
	rtDlgMu     sync.Mutex
	rtByHWND    = make(map[uintptr]*runtimeInstallDialog)
	rtPendByTID = make(map[uint32]*runtimeInstallDialog)
)

func reportFatalStartupError(err error) {
	if err != nil {
		showGUIErrorBox("LabexAgent", err.Error())
	}
}

func showGUIErrorBox(title, message string) {
	tPtr, _ := syscall.UTF16PtrFromString(title)
	mPtr, _ := syscall.UTF16PtrFromString(message)
	_, _, _ = procMessageBoxW.Call(0, uintptr(unsafe.Pointer(mPtr)), uintptr(unsafe.Pointer(tPtr)), rtMBOK|rtMBIconError)
}

func (win32RuntimePrompt) RunInstallSession(ctx context.Context, runAttempt func(context.Context) error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hInst, _, _ := procGetModuleHandleW.Call(0)
	if err := ensureRuntimeDialogClass(hInst); err != nil {
		return err
	}

	dlg := &runtimeInstallDialog{parentCtx: ctx, runAttempt: runAttempt}
	tid, _, _ := procGetCurrentThreadID.Call()
	rtDlgMu.Lock()
	rtPendByTID[uint32(tid)] = dlg
	rtDlgMu.Unlock()

	const width, height = 460, 220
	sx, _, _ := procGetSystemMetrics.Call(rtSMCXScreen)
	sy, _, _ := procGetSystemMetrics.Call(rtSMCYScreen)
	x := (int(sx) - width) / 2
	y := (int(sy) - height) / 2

	clsPtr, _ := syscall.UTF16PtrFromString(rtClassName)
	titlePtr, _ := syscall.UTF16PtrFromString("LabexAgent — 安装 WebView2 Runtime")
	style := uintptr(rtWSOverlapped | rtWSCaption | rtWSSysMenu | rtWSMinimizeBox)
	hwnd, _, createErr := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(clsPtr)),
		uintptr(unsafe.Pointer(titlePtr)),
		style,
		uintptr(x), uintptr(y), width, height,
		0, 0, hInst, 0,
	)

	rtDlgMu.Lock()
	delete(rtPendByTID, uint32(tid))
	rtDlgMu.Unlock()

	if hwnd == 0 {
		return fmt.Errorf("无法创建 WebView2 Runtime 安装引导窗口：%v", createErr)
	}
	dlg.hwnd = hwnd
	_, _, _ = procShowWindow.Call(hwnd, rtSWShow)
	_, _, _ = procUpdateWindow.Call(hwnd)
	_, _, _ = procSetForegroundWindow.Call(hwnd)
	dlg.startAttempt()

	var msg rtMsg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		switch int32(ret) {
		case -1:
			dlg.cancelActive()
			dlg.wg.Wait()
			return errors.New("win32 GetMessageW failed")
		case 0:
			dlg.cancelActive()
			dlg.wg.Wait()
			dlg.mu.Lock()
			cancelled, lastErr := dlg.cancelled, dlg.lastErr
			dlg.mu.Unlock()
			if cancelled {
				return errRuntimeInstallCancelled
			}
			return lastErr
		default:
			_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
			_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
		}
	}
}

func ensureRuntimeDialogClass(hInst uintptr) error {
	rtClassOnce.Do(func() {
		clsPtr, err := syscall.UTF16PtrFromString(rtClassName)
		if err != nil {
			rtClassErr = err
			return
		}
		cls := rtWndClassExW{
			CbSize:        uint32(unsafe.Sizeof(rtWndClassExW{})),
			LpfnWndProc:   rtCB,
			HInstance:     hInst,
			HbrBackground: rtColorWindow,
			LpszClassName: clsPtr,
		}
		atom, _, regErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&cls)))
		if atom == 0 {
			rtClassErr = regErr
		}
	})
	return rtClassErr
}

func (d *runtimeInstallDialog) initControls(hwnd, hInst uintptr) {
	font, _, _ := procGetStockObject.Call(rtDefaultGUIFont)
	staticCls, _ := syscall.UTF16PtrFromString("STATIC")
	btnCls, _ := syscall.UTF16PtrFromString("BUTTON")
	initTxt, _ := syscall.UTF16PtrFromString("未检测到 Microsoft Edge WebView2 Runtime，正在启动安装程序…")
	retryTxt, _ := syscall.UTF16PtrFromString("重试安装")
	closeTxt, _ := syscall.UTF16PtrFromString("关闭")

	d.labelHwnd, _, _ = procCreateWindowExW.Call(
		0, uintptr(unsafe.Pointer(staticCls)), uintptr(unsafe.Pointer(initTxt)),
		rtWSChild|rtWSVisible, 18, 16, 412, 115, hwnd, 0, hInst, 0,
	)
	d.retryHwnd, _, _ = procCreateWindowExW.Call(
		0, uintptr(unsafe.Pointer(btnCls)), uintptr(unsafe.Pointer(retryTxt)),
		rtWSChild|rtWSVisible|rtWSTabStop|rtBSDefPushBtn, 224, 142, 98, 28, hwnd, rtIDRetry, hInst, 0,
	)
	d.closeHwnd, _, _ = procCreateWindowExW.Call(
		0, uintptr(unsafe.Pointer(btnCls)), uintptr(unsafe.Pointer(closeTxt)),
		rtWSChild|rtWSVisible|rtWSTabStop|rtBSPushBtn, 332, 142, 98, 28, hwnd, rtIDClose, hInst, 0,
	)
	for _, h := range []uintptr{d.labelHwnd, d.retryHwnd, d.closeHwnd} {
		if h != 0 && font != 0 {
			_, _, _ = procSendMessageW.Call(h, rtWMSetFont, font, 1)
		}
	}
}

func (d *runtimeInstallDialog) startAttempt() {
	d.mu.Lock()
	if d.installing || d.cancelled {
		d.mu.Unlock()
		return
	}
	d.installing = true
	d.lastErr = nil
	ctx, cancel := context.WithCancel(d.parentCtx)
	d.attemptCnl = cancel
	d.mu.Unlock()

	d.setStatus("未检测到 Microsoft Edge WebView2 Runtime。\r\n\r\n正在通过安装目录的 Microsoft Evergreen 安装程序执行用户级安装（/silent /install），请稍候…", false)
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		err := d.runAttempt(ctx)
		d.mu.Lock()
		d.installing = false
		d.attemptCnl = nil
		d.lastErr = err
		d.mu.Unlock()
		if d.hwnd != 0 {
			_, _, _ = procPostMessageW.Call(d.hwnd, rtWMAppInstallDone, 0, 0)
		}
	}()
}

func (d *runtimeInstallDialog) cancelActive() {
	d.mu.Lock()
	d.cancelled = true
	cancel := d.attemptCnl
	d.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (d *runtimeInstallDialog) setStatus(text string, allowRetry bool) {
	if d.labelHwnd != 0 {
		ptr, _ := syscall.UTF16PtrFromString(text)
		_, _, _ = procSetWindowTextW.Call(d.labelHwnd, uintptr(unsafe.Pointer(ptr)))
	}
	if d.retryHwnd != 0 {
		enable := uintptr(0)
		if allowRetry {
			enable = 1
		}
		_, _, _ = procEnableWindow.Call(d.retryHwnd, enable)
	}
}

func runtimeDialogWndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	rtDlgMu.Lock()
	dlg := rtByHWND[hwnd]
	if dlg == nil {
		tid, _, _ := procGetCurrentThreadID.Call()
		if pending := rtPendByTID[uint32(tid)]; pending != nil {
			dlg = pending
			rtByHWND[hwnd] = pending
		}
	}
	rtDlgMu.Unlock()

	switch uint32(msg) {
	case rtWMCreate:
		if dlg != nil {
			hInst, _, _ := procGetModuleHandleW.Call(0)
			dlg.initControls(hwnd, hInst)
		}
		return 0
	case rtWMAppInstallDone:
		if dlg != nil {
			dlg.mu.Lock()
			err, cancelled := dlg.lastErr, dlg.cancelled
			dlg.mu.Unlock()
			if err == nil && !cancelled {
				_, _, _ = procDestroyWindow.Call(hwnd)
			} else if !cancelled {
				dlg.setStatus(err.Error()+"\r\n\r\n请点击“重试安装”，或手动从微软官网安装后重新打开 LabexAgent。", true)
			}
		}
		return 0
	case rtWMCommand:
		if dlg != nil {
			switch int(wParam & rtBMClickMask) {
			case rtIDRetry:
				dlg.startAttempt()
			case rtIDClose:
				dlg.cancelActive()
				_, _, _ = procDestroyWindow.Call(hwnd)
			}
		}
		return 0
	case rtWMClose:
		if dlg != nil {
			dlg.cancelActive()
		}
		_, _, _ = procDestroyWindow.Call(hwnd)
		return 0
	case rtWMDestroy:
		rtDlgMu.Lock()
		delete(rtByHWND, hwnd)
		rtDlgMu.Unlock()
		_, _, _ = procPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
	return r
}
