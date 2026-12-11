//go:build windows

// 唯一职责：Windows 原生目录选择器（IFileOpenDialog + FOS_PICKFOLDERS）。
//
// CGO_ENABLED=0 是硬约束，所以不能用 cgo 封装的 COM，只能走 syscall + vtable。
// 对话框必须在 runtime.LockOSThread() 的 goroutine 里跑：COM 的 apartment 绑定线程，
// 换线程调用会失败。owner 用 GetForegroundWindow()——用户点「浏览…」时前台窗口就是
// WebView2 窗口，对话框会正确地模态在它上面。
//
// vtable 下标按 shobjidl_core.h 的声明顺序数（IUnknown 0..2，IModalWindow 3，
// IFileDialog 4..25，IFileOpenDialog 26..27）。
package tray

import (
	"net/http"
	"runtime"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

var (
	ole32                    = syscall.NewLazyDLL("ole32.dll")
	procCoInitializeEx       = ole32.NewProc("CoInitializeEx")
	procCoUninitialize       = ole32.NewProc("CoUninitialize")
	procCoCreateInstance     = ole32.NewProc("CoCreateInstance")
	procCoTaskMemFree        = ole32.NewProc("CoTaskMemFree")
	procGetForegroundWindow  = user32.NewProc("GetForegroundWindow")
)

// comGUID 是 Win32 的 GUID 布局。
type comGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

var (
	// CLSID_FileOpenDialog {DC1C5A9C-E88A-4dde-A5A1-60F82A20AEF7}
	clsidFileOpenDialog = comGUID{
		Data1: 0xDC1C5A9C,
		Data2: 0xE88A,
		Data3: 0x4DDE,
		Data4: [8]byte{0xA5, 0xA1, 0x60, 0xF8, 0x2A, 0x20, 0xAE, 0xF7},
	}
	// IID_IFileOpenDialog {d57c7288-d4ad-4768-be02-9d969532d960}
	iidFileOpenDialog = comGUID{
		Data1: 0xD57C7288,
		Data2: 0xD4AD,
		Data3: 0x4768,
		Data4: [8]byte{0xBE, 0x02, 0x9D, 0x96, 0x95, 0x32, 0xD9, 0x60},
	}
)

const (
	coinitApartmentThreaded = 0x2
	clsctxInprocServer      = 0x1

	// IFileDialog 的 vtable 下标。
	vtblShow        = 3
	vtblSetOptions  = 9
	vtblGetOptions  = 10
	vtblSetTitle    = 17
	vtblGetResult   = 20
	// IShellItem 的 vtable 下标。
	shellItemGetDisplayName = 5

	// FILEOPENDIALOGOPTIONS
	fosNoChangeDir     = 0x00000008
	fosPickFolders     = 0x00000020
	fosForceFileSystem = 0x00000040
	fosPathMustExist   = 0x00000800

	// SIGDN_FILESYSPATH
	sigdnFileSystemPath = 0x80058000

	hresultCancelled = 0x800704C7 // HRESULT_FROM_WIN32(ERROR_CANCELLED)
)

type folderPickResult struct {
	path string
	ok   bool
	err  *ActionError
}

// pickFolder 弹系统目录选择器；用户取消时 ok 为 false 且没有错误。
func pickFolder() (string, bool, *ActionError) {
	resultCh := make(chan folderPickResult, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		resultCh <- pickFolderOnLockedThread()
	}()
	result := <-resultCh
	return result.path, result.ok, result.err
}

func pickFolderOnLockedThread() folderPickResult {
	// S_OK(0) 与 S_FALSE(1) 都表示成功：后者是「本线程已经初始化过」。
	if hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded); hr != 0 && hr != 1 {
		return folderPickResult{err: pickerError("初始化 COM 失败")}
	}
	defer procCoUninitialize.Call()

	var dialog unsafe.Pointer
	clsid := clsidFileOpenDialog
	iid := iidFileOpenDialog
	hr, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsid)),
		0,
		clsctxInprocServer,
		uintptr(unsafe.Pointer(&iid)),
		uintptr(unsafe.Pointer(&dialog)),
	)
	runtime.KeepAlive(&clsid)
	runtime.KeepAlive(&iid)
	if hr != 0 || dialog == nil {
		return folderPickResult{err: pickerError("无法创建目录选择器")}
	}
	defer comRelease(dialog)

	options := fosPickFolders | fosPathMustExist | fosForceFileSystem | fosNoChangeDir
	if hr := comCall(dialog, vtblSetOptions, uintptr(options)); hr != 0 {
		return folderPickResult{err: pickerError("无法配置目录选择器")}
	}
	if title, err := syscall.UTF16PtrFromString("选择文件夹"); err == nil {
		comCall(dialog, vtblSetTitle, uintptr(unsafe.Pointer(title)))
		runtime.KeepAlive(title)
	}

	owner, _, _ := procGetForegroundWindow.Call()
	hr = comCall(dialog, vtblShow, owner)
	if hr == hresultCancelled {
		return folderPickResult{ok: false}
	}
	if hr != 0 {
		return folderPickResult{err: pickerError("目录选择器打开失败")}
	}

	var item unsafe.Pointer
	if hr := comCall(dialog, vtblGetResult, uintptr(unsafe.Pointer(&item))); hr != 0 || item == nil {
		return folderPickResult{err: pickerError("读取所选目录失败")}
	}
	defer comRelease(item)

	var namePtr *uint16
	if hr := comCall(item, shellItemGetDisplayName, sigdnFileSystemPath, uintptr(unsafe.Pointer(&namePtr))); hr != 0 || namePtr == nil {
		return folderPickResult{err: pickerError("读取所选目录路径失败")}
	}
	defer procCoTaskMemFree.Call(uintptr(unsafe.Pointer(namePtr)))

	path := utf16PtrToString(namePtr)
	if path == "" {
		return folderPickResult{err: pickerError("所选目录路径为空")}
	}
	return folderPickResult{path: path, ok: true}
}

func pickerError(message string) *ActionError {
	return &ActionError{
		StatusCode: http.StatusInternalServerError,
		Code:       "picker_failed",
		Message:    message,
	}
}

// comCall 按 vtable 下标调用 COM 方法；obj 是接口指针（指向 vtable 指针）。
func comCall(obj unsafe.Pointer, index int, args ...uintptr) uintptr {
	vtbl := *(*unsafe.Pointer)(obj)
	proc := *(*uintptr)(unsafe.Add(vtbl, uintptr(index)*unsafe.Sizeof(uintptr(0))))
	all := make([]uintptr, 0, len(args)+1)
	all = append(all, uintptr(obj))
	all = append(all, args...)
	ret, _, _ := syscall.SyscallN(proc, all...)
	return ret
}

// comRelease 调用 IUnknown::Release（下标 2）。
func comRelease(obj unsafe.Pointer) {
	if obj != nil {
		comCall(obj, 2)
	}
}

// utf16PtrToString 读以 NUL 结尾的 UTF-16 串（CoTaskMemFree 释放前必须先读出来）。
func utf16PtrToString(ptr *uint16) string {
	if ptr == nil {
		return ""
	}
	length := 0
	for cursor := unsafe.Pointer(ptr); *(*uint16)(cursor) != 0; cursor = unsafe.Add(cursor, 2) {
		length++
	}
	return string(utf16.Decode(unsafe.Slice(ptr, length)))
}
