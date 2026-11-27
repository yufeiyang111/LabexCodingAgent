//go:build windows

package dirlock

import (
	"fmt"
	"syscall"
)

func acquireOSFileLock(lockPath string) (func() error, error) {
	pathPtr, err := syscall.UTF16PtrFromString(lockPath)
	if err != nil {
		return nil, err
	}
	// dwShareMode=0（FILE_SHARE_NONE）：任意第二个进程打开同一个锁文件都会立即触发
	// ERROR_SHARING_VIOLATION，不阻塞也不静默覆盖；进程崩溃退场时内核自动关闭句柄并解锁。
	handle, err := syscall.CreateFile(
		pathPtr,
		syscall.GENERIC_READ|syscall.GENERIC_WRITE,
		0,
		nil,
		syscall.OPEN_ALWAYS,
		syscall.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return nil, fmt.Errorf("CreateFile(FILE_SHARE_NONE): %w", err)
	}
	return func() error {
		return syscall.CloseHandle(handle)
	}, nil
}
