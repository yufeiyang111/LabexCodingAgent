//go:build windows

// 唯一职责（tray_windows.go）：实现 Windows 原生 Win32 系统托盘图标、弹出菜单与事件泵（CGO_ENABLED=0）。
package tray

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	procGetModuleHandleW    = kernel32.NewProc("GetModuleHandleW")
	procGetCurrentThreadID  = kernel32.NewProc("GetCurrentThreadId")
	procRegisterClassExW    = user32.NewProc("RegisterClassExW")
	procCreateWindowExW     = user32.NewProc("CreateWindowExW")
	procDestroyWindow       = user32.NewProc("DestroyWindow")
	procDefWindowProcW      = user32.NewProc("DefWindowProcW")
	procPostMessageW        = user32.NewProc("PostMessageW")
	procGetMessageW         = user32.NewProc("GetMessageW")
	procTranslateMessage    = user32.NewProc("TranslateMessage")
	procDispatchMessageW    = user32.NewProc("DispatchMessageW")
	procPostQuitMessage     = user32.NewProc("PostQuitMessage")
	procCreatePopupMenu     = user32.NewProc("CreatePopupMenu")
	procAppendMenuW         = user32.NewProc("AppendMenuW")
	procTrackPopupMenuEx    = user32.NewProc("TrackPopupMenuEx")
	procDestroyMenu         = user32.NewProc("DestroyMenu")
	procGetCursorPos        = user32.NewProc("GetCursorPos")
	procSetForegroundWindow = user32.NewProc("SetForegroundWindow")
	procLoadIconW           = user32.NewProc("LoadIconW")
	procCreateIconFromResEx = user32.NewProc("CreateIconFromResourceEx")
	procDestroyIcon         = user32.NewProc("DestroyIcon")
	procGetDpiForSystem     = user32.NewProc("GetDpiForSystem")
	procShellNotifyIconW    = shell32.NewProc("Shell_NotifyIconW")
)

var (
	winClassOnce  sync.Once
	winClassErr   error
	winWndProcCB  = syscall.NewCallback(trayWndProc)
	hostRegistryM sync.Mutex
	hostByHWND    = make(map[uintptr]*windowsHost)
	pendingByTID  = make(map[uint32]*windowsHost)
)

// PlatformSupportsNativeTray 报告 Windows 支持原生系统托盘。
func PlatformSupportsNativeTray() bool {
	return true
}

type windowsHost struct {
	openOnStart bool
	hub         *StateHub
	ctrl        *Controller
	hwnd        uintptr
	icon        uintptr
	iconOwned   bool
	lastState   string
	menuModel   MenuModel
}

// NewDefaultHost 返回 Windows 原生系统托盘宿主。
func NewDefaultHost(openOnStart bool) Host {
	return &windowsHost{openOnStart: openOnStart}
}

func newDefaultHost(openOnStart bool) Host {
	return NewDefaultHost(openOnStart)
}

func (h *windowsHost) Run(ctx context.Context, hub *StateHub, ctrl *Controller) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	h.hub = hub
	h.ctrl = ctrl
	hInstance, _, _ := procGetModuleHandleW.Call(0)
	if err := ensureTrayWindowClass(hInstance); err != nil {
		return fmt.Errorf("当前会话不支持系统托盘（无头运行请使用 labex-daemon run）：%w", err)
	}

	tid, _, _ := procGetCurrentThreadID.Call()
	hostRegistryM.Lock()
	pendingByTID[uint32(tid)] = h
	hostRegistryM.Unlock()

	classPtr, _ := syscall.UTF16PtrFromString(TrayWindowClassName)
	titlePtr, _ := syscall.UTF16PtrFromString("LabexAgent Tray")
	hwnd, _, createErr := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(classPtr)),
		uintptr(unsafe.Pointer(titlePtr)),
		wsOverlapped,
		0, 0, 0, 0,
		0, 0, hInstance, 0,
	)

	hostRegistryM.Lock()
	delete(pendingByTID, uint32(tid))
	hostRegistryM.Unlock()

	if hwnd == 0 {
		return fmt.Errorf("无法创建系统托盘窗口（无头运行请使用 labex-daemon run）：%v", createErr)
	}
	h.hwnd = hwnd
	hostRegistryM.Lock()
	hostByHWND[hwnd] = h
	hostRegistryM.Unlock()
	defer func() {
		hostRegistryM.Lock()
		delete(hostByHWND, hwnd)
		hostRegistryM.Unlock()
	}()

	if err := h.addNotifyIcon(); err != nil {
		_, _, _ = procDestroyWindow.Call(hwnd)
		return fmt.Errorf("无法注册系统托盘图标（无头运行请使用 labex-daemon run）：%w", err)
	}
	defer h.removeNotifyIcon()

	unsubscribe := hub.Subscribe(func(Snapshot) {
		_, _, _ = procPostMessageW.Call(hwnd, wmTrayRefresh, 0, 0)
	})
	defer unsubscribe()

	stopWatch := make(chan struct{})
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		select {
		case <-ctx.Done():
			_, _, _ = procPostMessageW.Call(hwnd, wmTrayQuit, 0, 0)
		case <-stopWatch:
		}
	}()
	defer func() {
		close(stopWatch)
		<-watchDone
	}()

	if h.openOnStart {
		h.openDashboardAsync()
	}

	var msg winMsg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		switch int32(ret) {
		case -1:
			return errors.New("win32 GetMessageW failed")
		case 0:
			return nil
		default:
			_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
			_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
		}
	}
}

func ensureTrayWindowClass(hInstance uintptr) error {
	winClassOnce.Do(func() {
		classPtr, err := syscall.UTF16PtrFromString(TrayWindowClassName)
		if err != nil {
			winClassErr = err
			return
		}
		cls := wndClassExW{
			CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
			Style:         csHRedraw | csVRedraw,
			LpfnWndProc:   winWndProcCB,
			HInstance:     hInstance,
			LpszClassName: classPtr,
		}
		atom, _, regErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&cls)))
		if atom == 0 {
			winClassErr = regErr
		}
	})
	return winClassErr
}

func (h *windowsHost) addNotifyIcon() error {
	snap := h.hub.Snapshot()
	h.menuModel = BuildMenuModel(snap)
	h.icon, h.iconOwned = createTrayIconHandle(snap.ConnectionState)
	h.lastState = snap.ConnectionState

	nid := h.buildNotifyIconData(nifMessage|nifIcon|nifTip, h.menuModel.Tooltip)
	ok, _, err := procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
	if ok == 0 {
		h.releaseIcon()
		return err
	}
	return nil
}

func (h *windowsHost) refreshNotifyIcon() {
	snap := h.hub.Snapshot()
	h.menuModel = BuildMenuModel(snap)
	flags := uint32(nifTip)
	if snap.ConnectionState != h.lastState {
		newIcon, owned := createTrayIconHandle(snap.ConnectionState)
		if newIcon != 0 {
			h.releaseIcon()
			h.icon = newIcon
			h.iconOwned = owned
			h.lastState = snap.ConnectionState
			flags |= nifIcon
		}
	}
	nid := h.buildNotifyIconData(flags, h.menuModel.Tooltip)
	_, _, _ = procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}

func (h *windowsHost) removeNotifyIcon() {
	if h.hwnd != 0 {
		nid := h.buildNotifyIconData(0, "")
		_, _, _ = procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
	}
	h.releaseIcon()
}

func (h *windowsHost) releaseIcon() {
	if h.iconOwned && h.icon != 0 {
		_, _, _ = procDestroyIcon.Call(h.icon)
	}
	h.icon = 0
	h.iconOwned = false
}

func (h *windowsHost) buildNotifyIconData(flags uint32, tip string) notifyIconDataW {
	nid := notifyIconDataW{
		CbSize:           uint32(unsafe.Sizeof(notifyIconDataW{})),
		HWnd:             h.hwnd,
		UID:              1,
		UFlags:           flags,
		UCallbackMessage: wmTrayCallback,
		HIcon:            h.icon,
	}
	if tip != "" {
		writeUTF16Fixed(nid.SzTip[:], tip)
	}
	return nid
}

func (h *windowsHost) showContextMenu() {
	h.hub.RefreshFromSources()
	model := BuildMenuModel(h.hub.Snapshot())
	h.menuModel = model

	hMenu := buildWin32Menu(model.Items)
	if hMenu == 0 {
		return
	}
	defer procDestroyMenu.Call(hMenu)

	var pt winPoint
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	_, _, _ = procSetForegroundWindow.Call(h.hwnd)
	cmdID, _, _ := procTrackPopupMenuEx.Call(
		hMenu,
		tpmLeftAlign|tpmBottomAlign|tpmReturnCmd|tpmRightButton,
		uintptr(pt.X),
		uintptr(pt.Y),
		h.hwnd,
		0,
	)
	_, _, _ = procPostMessageW.Call(h.hwnd, wmNull, 0, 0)
	if cmdID == 0 {
		return
	}
	item, ok := model.FindByID(int(cmdID))
	if !ok {
		return
	}
	if item.Action == ActionOpenDashboard {
		h.openDashboardAsync()
		return
	}
	if err := h.ctrl.HandleMenuAction(item); err != nil {
		fmt.Fprintf(os.Stderr, "[tray] 操作失败：%v\n", err)
	}
}

func buildWin32Menu(items []MenuItem) uintptr {
	hMenu, _, _ := procCreatePopupMenu.Call()
	if hMenu == 0 {
		return 0
	}
	for _, item := range items {
		if item.Separator {
			_, _, _ = procAppendMenuW.Call(hMenu, mfSeparator, 0, 0)
			continue
		}
		textPtr, err := syscall.UTF16PtrFromString(item.Label)
		if err != nil {
			continue
		}
		stateFlag := uintptr(mfEnabled)
		if !item.Enabled {
			stateFlag = mfGrayed | mfDisabled
		}
		if len(item.Children) > 0 {
			subMenu := buildWin32Menu(item.Children)
			if subMenu == 0 {
				continue
			}
			_, _, _ = procAppendMenuW.Call(hMenu, mfPopup|stateFlag, subMenu, uintptr(unsafe.Pointer(textPtr)))
			continue
		}
		_, _, _ = procAppendMenuW.Call(hMenu, mfString|stateFlag, uintptr(item.ID), uintptr(unsafe.Pointer(textPtr)))
	}
	return hMenu
}

func trayWndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	hostRegistryM.Lock()
	host := hostByHWND[hwnd]
	if host == nil {
		tid, _, _ := procGetCurrentThreadID.Call()
		if pending := pendingByTID[uint32(tid)]; pending != nil {
			host = pending
			hostByHWND[hwnd] = pending
		}
	}
	hostRegistryM.Unlock()

	switch uint32(msg) {
	case wmTrayCallback:
		if host != nil {
			switch uint32(lParam) {
			case wmRButtonUp, wmContextMenu:
				host.showContextMenu()
			case wmLButtonUp, wmLButtonDblClk:
				host.openDashboardAsync()
			}
		}
		return 0
	case wmTrayRefresh:
		if host != nil {
			host.refreshNotifyIcon()
		}
		return 0
	case wmTrayQuit:
		_, _, _ = procDestroyWindow.Call(hwnd)
		return 0
	case wmDestroy:
		_, _, _ = procPostQuitMessage.Call(0)
		return 0
	case wmNCDestroy:
		hostRegistryM.Lock()
		delete(hostByHWND, hwnd)
		hostRegistryM.Unlock()
	}

	ret, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
	return ret
}
