package edge

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

type _ICoreWebView2NewWindowRequestedEventArgsVtbl struct {
	_IUnknownVtbl
	GetUri             ComProc
	PutNewWindow       ComProc
	GetNewWindow       ComProc
	PutHandled         ComProc
	GetHandled         ComProc
	GetIsUserInitiated ComProc
	GetDeferral        ComProc
	GetWindowFeatures  ComProc
}

type ICoreWebView2NewWindowRequestedEventArgs struct {
	vtbl *_ICoreWebView2NewWindowRequestedEventArgsVtbl
}

func (i *ICoreWebView2NewWindowRequestedEventArgs) GetUri() (string, error) {
	var uri *uint16
	hr, _, err := i.vtbl.GetUri.Call(
		uintptr(unsafe.Pointer(i)),
		uintptr(unsafe.Pointer(&uri)),
	)
	if int32(hr) < 0 {
		return "", fmt.Errorf("NewWindowRequested.GetUri HRESULT 0x%08x", uint32(hr))
	}
	if err != windows.ERROR_SUCCESS {
		return "", err
	}
	value := windows.UTF16PtrToString(uri)
	windows.CoTaskMemFree(unsafe.Pointer(uri))
	return value, nil
}

func (i *ICoreWebView2NewWindowRequestedEventArgs) PutHandled(handled bool) error {
	hr, _, err := i.vtbl.PutHandled.Call(
		uintptr(unsafe.Pointer(i)),
		uintptr(boolToInt(handled)),
	)
	if int32(hr) < 0 {
		return fmt.Errorf("NewWindowRequested.PutHandled HRESULT 0x%08x", uint32(hr))
	}
	if err != windows.ERROR_SUCCESS {
		return err
	}
	return nil
}

func (i *ICoreWebView2NewWindowRequestedEventArgs) GetIsUserInitiated() (bool, error) {
	var initiated int32
	hr, _, err := i.vtbl.GetIsUserInitiated.Call(
		uintptr(unsafe.Pointer(i)),
		uintptr(unsafe.Pointer(&initiated)),
	)
	if int32(hr) < 0 {
		return false, fmt.Errorf("NewWindowRequested.GetIsUserInitiated HRESULT 0x%08x", uint32(hr))
	}
	if err != windows.ERROR_SUCCESS {
		return false, err
	}
	return initiated != 0, nil
}
