package edge

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

type _ICoreWebView2NavigationStartingEventArgsVtbl struct {
	_IUnknownVtbl
	GetUri             ComProc
	GetNavigationId    ComProc
	GetIsUserInitiated ComProc
	GetIsRedirected    ComProc
	GetRequestHeaders  ComProc
	GetCancel          ComProc
	PutCancel          ComProc
}

type ICoreWebView2NavigationStartingEventArgs struct {
	vtbl *_ICoreWebView2NavigationStartingEventArgsVtbl
}

func (i *ICoreWebView2NavigationStartingEventArgs) GetUri() (string, error) {
	var uri *uint16
	hr, _, err := i.vtbl.GetUri.Call(
		uintptr(unsafe.Pointer(i)),
		uintptr(unsafe.Pointer(&uri)),
	)
	if int32(hr) < 0 {
		return "", fmt.Errorf("NavigationStarting.GetUri HRESULT 0x%08x", uint32(hr))
	}
	if err != windows.ERROR_SUCCESS {
		return "", err
	}
	value := windows.UTF16PtrToString(uri)
	windows.CoTaskMemFree(unsafe.Pointer(uri))
	return value, nil
}

func (i *ICoreWebView2NavigationStartingEventArgs) PutCancel(cancel bool) error {
	hr, _, err := i.vtbl.PutCancel.Call(
		uintptr(unsafe.Pointer(i)),
		uintptr(boolToInt(cancel)),
	)
	if int32(hr) < 0 {
		return fmt.Errorf("NavigationStarting.PutCancel HRESULT 0x%08x", uint32(hr))
	}
	if err != windows.ERROR_SUCCESS {
		return err
	}
	return nil
}
