package edge

// ICoreWebView2Frame is the sender interface for frame navigation events.
// This fork does not invoke methods on the frame interface.
type ICoreWebView2Frame struct {
	vtbl *_IUnknownVtbl
}

type _ICoreWebView2FrameNavigationStartingEventHandlerVtbl struct {
	_IUnknownVtbl
	Invoke ComProc
}

type ICoreWebView2FrameNavigationStartingEventHandler struct {
	vtbl *_ICoreWebView2FrameNavigationStartingEventHandlerVtbl
	impl _ICoreWebView2FrameNavigationStartingEventHandlerImpl
}

type _ICoreWebView2FrameNavigationStartingEventHandlerImpl interface {
	_IUnknownImpl
	FrameNavigationStarting(sender *ICoreWebView2Frame, args *ICoreWebView2FrameNavigationStartingEventArgs) uintptr
}

func _ICoreWebView2FrameNavigationStartingEventHandlerIUnknownQueryInterface(this *ICoreWebView2FrameNavigationStartingEventHandler, refiid, object uintptr) uintptr {
	return this.impl.QueryInterface(refiid, object)
}

func _ICoreWebView2FrameNavigationStartingEventHandlerIUnknownAddRef(this *ICoreWebView2FrameNavigationStartingEventHandler) uintptr {
	return this.impl.AddRef()
}

func _ICoreWebView2FrameNavigationStartingEventHandlerIUnknownRelease(this *ICoreWebView2FrameNavigationStartingEventHandler) uintptr {
	return this.impl.Release()
}

func _ICoreWebView2FrameNavigationStartingEventHandlerInvoke(this *ICoreWebView2FrameNavigationStartingEventHandler, sender *ICoreWebView2Frame, args *ICoreWebView2FrameNavigationStartingEventArgs) uintptr {
	return this.impl.FrameNavigationStarting(sender, args)
}

var _ICoreWebView2FrameNavigationStartingEventHandlerFn = _ICoreWebView2FrameNavigationStartingEventHandlerVtbl{
	_IUnknownVtbl{
		NewComProc(_ICoreWebView2FrameNavigationStartingEventHandlerIUnknownQueryInterface),
		NewComProc(_ICoreWebView2FrameNavigationStartingEventHandlerIUnknownAddRef),
		NewComProc(_ICoreWebView2FrameNavigationStartingEventHandlerIUnknownRelease),
	},
	NewComProc(_ICoreWebView2FrameNavigationStartingEventHandlerInvoke),
}

func newICoreWebView2FrameNavigationStartingEventHandler(impl _ICoreWebView2FrameNavigationStartingEventHandlerImpl) *ICoreWebView2FrameNavigationStartingEventHandler {
	return &ICoreWebView2FrameNavigationStartingEventHandler{
		vtbl: &_ICoreWebView2FrameNavigationStartingEventHandlerFn,
		impl: impl,
	}
}
