//go:build windows

package tray

import (
	"runtime"
	"testing"
	"unsafe"
)

// TestFolderPickerCreatesDialogAndSetsPickFoldersOptions 不弹对话框，只验证
// CLSID / IID 与 vtable 下标是对的：SetOptions 之后 GetOptions 必须带上 FOS_PICKFOLDERS。
//
// 这是本轮唯一的技术风险（纯 syscall 调 COM vtable），所以用测试钉住而不是等实机点开。
func TestFolderPickerCreatesDialogAndSetsPickFoldersOptions(t *testing.T) {
	type outcome struct {
		options uintptr
		err     string
	}
	done := make(chan outcome, 1)

	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		if hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded); hr != 0 && hr != 1 {
			done <- outcome{err: "CoInitializeEx 失败"}
			return
		}
		defer procCoUninitialize.Call()

		var dialog unsafe.Pointer
		clsid, iid := clsidFileOpenDialog, iidFileOpenDialog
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
			done <- outcome{err: "CoCreateInstance 失败（CLSID/IID 或 vtable 不对）"}
			return
		}
		defer comRelease(dialog)

		want := fosPickFolders | fosPathMustExist | fosForceFileSystem | fosNoChangeDir
		if hr := comCall(dialog, vtblSetOptions, uintptr(want)); hr != 0 {
			done <- outcome{err: "SetOptions 失败（vtable 下标不对）"}
			return
		}

		var options uintptr
		if hr := comCall(dialog, vtblGetOptions, uintptr(unsafe.Pointer(&options))); hr != 0 {
			done <- outcome{err: "GetOptions 失败（vtable 下标不对）"}
			return
		}
		done <- outcome{options: options}
	}()

	result := <-done
	if result.err != "" {
		t.Fatalf("%s", result.err)
	}
	if result.options&fosPickFolders == 0 {
		t.Fatalf("选项里必须带 FOS_PICKFOLDERS：0x%x", result.options)
	}
	if result.options&fosPathMustExist == 0 {
		t.Fatalf("选项里必须带 FOS_PATHMUSTEXIST：0x%x", result.options)
	}
}
