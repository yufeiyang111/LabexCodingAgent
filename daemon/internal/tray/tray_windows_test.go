//go:build windows

package tray

import (
	"testing"
	"unsafe"
)

func TestWindowsStructsMatchWin32ABILayout(t *testing.T) {
	// Win64 下 tagNOTIFYICONDATAW 精确为 976 字节，tagMSG 为 48 字节。
	if unsafe.Sizeof(uintptr(0)) == 8 {
		if got := unsafe.Sizeof(notifyIconDataW{}); got != 976 {
			t.Fatalf("sizeof(notifyIconDataW) = %d, want 976", got)
		}
		if got := unsafe.Sizeof(winMsg{}); got != 48 {
			t.Fatalf("sizeof(winMsg) = %d, want 48", got)
		}
		if got := unsafe.Sizeof(wndClassExW{}); got != 80 {
			t.Fatalf("sizeof(wndClassExW) = %d, want 80", got)
		}
	}
}

func TestWindowsTrayIconCreationAndCleanup(t *testing.T) {
	for _, state := range []string{"connected", "pending", "retry", "revoked", "unpaired"} {
		if len(trayIconForState(state)) == 0 {
			t.Fatalf("state %s has no embedded icon asset", state)
		}
		icon, owned := createTrayIconHandle(state)
		if icon == 0 {
			t.Fatalf("createTrayIconHandle(%s) returned 0", state)
		}
		if owned {
			_, _, _ = procDestroyIcon.Call(icon)
		}
	}
}
