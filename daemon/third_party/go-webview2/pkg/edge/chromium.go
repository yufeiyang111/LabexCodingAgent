//go:build windows
// +build windows

package edge

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/jchv/go-webview2/internal/routing"
	"github.com/jchv/go-webview2/internal/w32"
	"golang.org/x/sys/windows"
)

type initOnceScriptRegistration struct {
	chromium *Chromium
	handler  *iCoreWebView2AddScriptToExecuteOnDocumentCreatedCompletedHandler
	removal  routing.OnceScriptRemoval
	onAdded  func(error)
}

func (r *initOnceScriptRegistration) QueryInterface(refiid, object uintptr) uintptr {
	return r.chromium.QueryInterface(refiid, object)
}

func (r *initOnceScriptRegistration) AddRef() uintptr {
	return r.chromium.AddRef()
}

func (r *initOnceScriptRegistration) Release() uintptr {
	return r.chromium.Release()
}

func (r *initOnceScriptRegistration) ScriptAdded(result uintptr, scriptID *uint16) uintptr {
	id := ""
	if scriptID != nil {
		// scriptID 由 WebView2 持有，仅在本次回调期间有效；调用方不得释放，
		// 否则会与 WebView2 自身的释放重叠并破坏堆。
		id = windows.UTF16PtrToString(scriptID)
	}
	if int32(result) < 0 {
		err := fmt.Errorf("AddScriptToExecuteOnDocumentCreated HRESULT %08x", uint32(result))
		log.Printf("Error adding one-time WebView2 script: %v", err)
		r.chromium.dropInitOnceScriptRegistration(r)
		if r.onAdded != nil {
			cb := r.onAdded
			r.onAdded = nil
			cb(err)
		}
		return 0
	}
	if id == "" {
		err := fmt.Errorf("WebView2 returned an empty one-time script id")
		log.Printf("%v", err)
		r.chromium.dropInitOnceScriptRegistration(r)
		if r.onAdded != nil {
			cb := r.onAdded
			r.onAdded = nil
			cb(err)
		}
		return 0
	}
	if r.onAdded != nil {
		cb := r.onAdded
		r.onAdded = nil
		cb(nil)
	}
	r.removeIfReady(r.removal.Register(id))
	return 0
}

func (r *initOnceScriptRegistration) navigationCompleted() {
	r.removeIfReady(r.removal.NavigationCompleted(true))
}

func (r *initOnceScriptRegistration) removeIfReady(scriptID string, ready bool) {
	if !ready {
		return
	}
	err := r.chromium.removeDocumentCreatedScript(scriptID)
	r.removal.RemovalResult(err == nil)
	if err != nil {
		log.Printf("Error removing one-time WebView2 script: %v", err)
		return
	}
	r.chromium.dropInitOnceScriptRegistration(r)
}

type Chromium struct {
	hwnd                    uintptr
	focusOnInit             bool
	DisableMessageBridge    bool
	controller              *ICoreWebView2Controller
	webview                 *ICoreWebView2
	inited                  uintptr
	envCompleted            *iCoreWebView2CreateCoreWebView2EnvironmentCompletedHandler
	controllerCompleted     *iCoreWebView2CreateCoreWebView2ControllerCompletedHandler
	webMessageReceived      *iCoreWebView2WebMessageReceivedEventHandler
	permissionRequested     *iCoreWebView2PermissionRequestedEventHandler
	webResourceRequested    *iCoreWebView2WebResourceRequestedEventHandler
	acceleratorKeyPressed   *ICoreWebView2AcceleratorKeyPressedEventHandler
	navigationCompleted     *ICoreWebView2NavigationCompletedEventHandler
	navigationStarting      *ICoreWebView2NavigationStartingEventHandler
	frameNavigationStarting *ICoreWebView2FrameNavigationStartingEventHandler
	newWindowRequested      *ICoreWebView2NewWindowRequestedEventHandler
	initOnceScriptsMu       sync.Mutex
	initOnceScripts         []*initOnceScriptRegistration

	environment *ICoreWebView2Environment

	// Settings
	DataPath string

	// permissions
	permissions      map[CoreWebView2PermissionKind]CoreWebView2PermissionState
	globalPermission *CoreWebView2PermissionState

	// Callbacks
	MessageCallback                   func(string)
	WebResourceRequestedCallback      func(request *ICoreWebView2WebResourceRequest, args *ICoreWebView2WebResourceRequestedEventArgs)
	NavigationCompletedCallback       func(sender *ICoreWebView2, args *ICoreWebView2NavigationCompletedEventArgs)
	NavigationCompletedDetailCallback func(uri string, isSuccess bool)
	NavigationStartingCallback        func(uri string) bool
	NewWindowRequestedCallback        func(uri string, userInitiated bool) bool
	AcceleratorKeyCallback            func(uint) bool
}

func NewChromium() *Chromium {
	e := &Chromium{}
	/*
	 All these handlers are passed to native code through syscalls with 'uintptr(unsafe.Pointer(handler))' and we know
	 that a pointer to those will be kept in the native code. Furthermore these handlers als contain pointer to other Go
	 structs like the vtable.
	 This violates the unsafe.Pointer rule '(4) Conversion of a Pointer to a uintptr when calling syscall.Syscall.' because
	 theres no guarantee that Go doesn't move these objects.
	 AFAIK currently the Go runtime doesn't move HEAP objects, so we should be safe with these handlers. But they don't
	 guarantee it, because in the future Go might use a compacting GC.
	 There's a proposal to add a runtime.Pin function, to prevent moving pinned objects, which would allow to easily fix
	 this issue by just pinning the handlers. The https://go-review.googlesource.com/c/go/+/367296/ should land in Go 1.19.
	*/
	e.envCompleted = newICoreWebView2CreateCoreWebView2EnvironmentCompletedHandler(e)
	e.controllerCompleted = newICoreWebView2CreateCoreWebView2ControllerCompletedHandler(e)
	e.webMessageReceived = newICoreWebView2WebMessageReceivedEventHandler(e)
	e.permissionRequested = newICoreWebView2PermissionRequestedEventHandler(e)
	e.webResourceRequested = newICoreWebView2WebResourceRequestedEventHandler(e)
	e.acceleratorKeyPressed = newICoreWebView2AcceleratorKeyPressedEventHandler(e)
	e.navigationCompleted = newICoreWebView2NavigationCompletedEventHandler(e)
	e.navigationStarting = newICoreWebView2NavigationStartingEventHandler(e)
	e.frameNavigationStarting = newICoreWebView2FrameNavigationStartingEventHandler(e)
	e.newWindowRequested = newICoreWebView2NewWindowRequestedEventHandler(e)
	e.permissions = make(map[CoreWebView2PermissionKind]CoreWebView2PermissionState)

	return e
}

func (e *Chromium) Embed(hwnd uintptr) bool {
	e.hwnd = hwnd

	dataPath := e.DataPath
	if dataPath == "" {
		currentExePath := make([]uint16, windows.MAX_PATH)
		_, err := windows.GetModuleFileName(windows.Handle(0), &currentExePath[0], windows.MAX_PATH)
		if err != nil {
			// What to do here?
			return false
		}
		currentExeName := filepath.Base(windows.UTF16ToString(currentExePath))
		dataPath = filepath.Join(os.Getenv("AppData"), currentExeName)
	}

	res, err := createCoreWebView2EnvironmentWithOptions(nil, windows.StringToUTF16Ptr(dataPath), 0, e.envCompleted)
	if err != nil {
		log.Printf("Error calling Webview2Loader: %v", err)
		return false
	} else if res != 0 {
		log.Printf("Result: %08x", res)
		return false
	}
	var msg w32.Msg
	for {
		if atomic.LoadUintptr(&e.inited) != 0 {
			break
		}
		r, _, _ := w32.User32GetMessageW.Call(
			uintptr(unsafe.Pointer(&msg)),
			0,
			0,
			0,
		)
		if r == 0 {
			break
		}
		_, _, _ = w32.User32TranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		_, _, _ = w32.User32DispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}
	if !e.DisableMessageBridge {
		e.Init("window.external={invoke:s=>window.chrome.webview.postMessage(s)}")
	}
	return true
}

func (e *Chromium) Navigate(url string) {
	_, _, _ = e.webview.vtbl.Navigate.Call(
		uintptr(unsafe.Pointer(e.webview)),
		uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(url))),
	)
}

func (e *Chromium) NavigateToString(htmlContent string) {
	_, _, _ = e.webview.vtbl.NavigateToString.Call(
		uintptr(unsafe.Pointer(e.webview)),
		uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(htmlContent))),
	)
}

func (e *Chromium) Init(script string) {
	_, _, _ = e.webview.vtbl.AddScriptToExecuteOnDocumentCreated.Call(
		uintptr(unsafe.Pointer(e.webview)),
		uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(script))),
		0,
	)
}

func (e *Chromium) InitOnce(script string) {
	e.InitOnceWithCallback(script, nil)
}

func (e *Chromium) InitOnceWithCallback(script string, onAdded func(error)) {
	registration := &initOnceScriptRegistration{chromium: e, onAdded: onAdded}
	registration.handler = newICoreWebView2AddScriptToExecuteOnDocumentCreatedCompletedHandler(registration)
	e.initOnceScriptsMu.Lock()
	e.initOnceScripts = append(e.initOnceScripts, registration)
	e.initOnceScriptsMu.Unlock()

	scriptPtr, err := windows.UTF16PtrFromString(script)
	if err != nil {
		e.dropInitOnceScriptRegistration(registration)
		log.Printf("Error encoding one-time WebView2 script: %v", err)
		if onAdded != nil {
			onAdded(err)
		}
		return
	}
	hresult, _, _ := e.webview.vtbl.AddScriptToExecuteOnDocumentCreated.Call(
		uintptr(unsafe.Pointer(e.webview)),
		uintptr(unsafe.Pointer(scriptPtr)),
		uintptr(unsafe.Pointer(registration.handler)),
	)
	if int32(hresult) < 0 {
		e.dropInitOnceScriptRegistration(registration)
		regErr := fmt.Errorf("AddScriptToExecuteOnDocumentCreated failed: HRESULT %08x", uint32(hresult))
		log.Printf("Error registering one-time WebView2 script: %v", regErr)
		if onAdded != nil {
			onAdded(regErr)
		}
	}
}

func (e *Chromium) Eval(script string) {
	_script, err := windows.UTF16PtrFromString(script)
	if err != nil {
		log.Fatal(err)
	}

	_, _, _ = e.webview.vtbl.ExecuteScript.Call(
		uintptr(unsafe.Pointer(e.webview)),
		uintptr(unsafe.Pointer(_script)),
		0,
	)
}

func (e *Chromium) Show() error {
	return e.controller.PutIsVisible(true)
}

func (e *Chromium) Hide() error {
	return e.controller.PutIsVisible(false)
}

func (e *Chromium) QueryInterface(_, _ uintptr) uintptr {
	return 0
}

func (e *Chromium) AddRef() uintptr {
	return 1
}

func (e *Chromium) Release() uintptr {
	return 1
}

func (e *Chromium) EnvironmentCompleted(res uintptr, env *ICoreWebView2Environment) uintptr {
	if int64(res) < 0 {
		log.Fatalf("Creating environment failed with %08x", res)
	}
	_, _, _ = env.vtbl.AddRef.Call(uintptr(unsafe.Pointer(env)))
	e.environment = env

	_, _, _ = env.vtbl.CreateCoreWebView2Controller.Call(
		uintptr(unsafe.Pointer(env)),
		e.hwnd,
		uintptr(unsafe.Pointer(e.controllerCompleted)),
	)
	return 0
}

func (e *Chromium) CreateCoreWebView2ControllerCompleted(res uintptr, controller *ICoreWebView2Controller) uintptr {
	if int64(res) < 0 {
		log.Fatalf("Creating controller failed with %08x", res)
	}
	_, _, _ = controller.vtbl.AddRef.Call(uintptr(unsafe.Pointer(controller)))
	e.controller = controller

	var token _EventRegistrationToken
	_, _, _ = controller.vtbl.GetCoreWebView2.Call(
		uintptr(unsafe.Pointer(controller)),
		uintptr(unsafe.Pointer(&e.webview)),
	)
	_, _, _ = e.webview.vtbl.AddRef.Call(
		uintptr(unsafe.Pointer(e.webview)),
	)
	if !e.DisableMessageBridge {
		_, _, _ = e.webview.vtbl.AddWebMessageReceived.Call(
			uintptr(unsafe.Pointer(e.webview)),
			uintptr(unsafe.Pointer(e.webMessageReceived)),
			uintptr(unsafe.Pointer(&token)),
		)
	}
	_, _, _ = e.webview.vtbl.AddPermissionRequested.Call(
		uintptr(unsafe.Pointer(e.webview)),
		uintptr(unsafe.Pointer(e.permissionRequested)),
		uintptr(unsafe.Pointer(&token)),
	)
	_, _, _ = e.webview.vtbl.AddWebResourceRequested.Call(
		uintptr(unsafe.Pointer(e.webview)),
		uintptr(unsafe.Pointer(e.webResourceRequested)),
		uintptr(unsafe.Pointer(&token)),
	)
	_, _, _ = e.webview.vtbl.AddNavigationCompleted.Call(
		uintptr(unsafe.Pointer(e.webview)),
		uintptr(unsafe.Pointer(e.navigationCompleted)),
		uintptr(unsafe.Pointer(&token)),
	)
	_, _, _ = e.webview.vtbl.AddNavigationStarting.Call(
		uintptr(unsafe.Pointer(e.webview)),
		uintptr(unsafe.Pointer(e.navigationStarting)),
		uintptr(unsafe.Pointer(&token)),
	)
	_, _, _ = e.webview.vtbl.AddFrameNavigationStarting.Call(
		uintptr(unsafe.Pointer(e.webview)),
		uintptr(unsafe.Pointer(e.frameNavigationStarting)),
		uintptr(unsafe.Pointer(&token)),
	)
	_, _, _ = e.webview.vtbl.AddNewWindowRequested.Call(
		uintptr(unsafe.Pointer(e.webview)),
		uintptr(unsafe.Pointer(e.newWindowRequested)),
		uintptr(unsafe.Pointer(&token)),
	)

	_ = e.controller.AddAcceleratorKeyPressed(e.acceleratorKeyPressed, &token)

	atomic.StoreUintptr(&e.inited, 1)

	if e.focusOnInit {
		e.Focus()
	}

	return 0
}

func (e *Chromium) MessageReceived(sender *ICoreWebView2, args *iCoreWebView2WebMessageReceivedEventArgs) uintptr {
	var message *uint16
	_, _, _ = args.vtbl.TryGetWebMessageAsString.Call(
		uintptr(unsafe.Pointer(args)),
		uintptr(unsafe.Pointer(&message)),
	)
	if e.MessageCallback != nil {
		e.MessageCallback(w32.Utf16PtrToString(message))
	}
	_, _, _ = sender.vtbl.PostWebMessageAsString.Call(
		uintptr(unsafe.Pointer(sender)),
		uintptr(unsafe.Pointer(message)),
	)
	windows.CoTaskMemFree(unsafe.Pointer(message))
	return 0
}

func (e *Chromium) SetPermission(kind CoreWebView2PermissionKind, state CoreWebView2PermissionState) {
	e.permissions[kind] = state
}

func (e *Chromium) SetGlobalPermission(state CoreWebView2PermissionState) {
	e.globalPermission = &state
}

func (e *Chromium) PermissionRequested(_ *ICoreWebView2, args *iCoreWebView2PermissionRequestedEventArgs) uintptr {
	var kind CoreWebView2PermissionKind
	_, _, _ = args.vtbl.GetPermissionKind.Call(
		uintptr(unsafe.Pointer(args)),
		uintptr(unsafe.Pointer(&kind)),
	)
	var result CoreWebView2PermissionState
	if e.globalPermission != nil {
		result = *e.globalPermission
	} else {
		var ok bool
		result, ok = e.permissions[kind]
		if !ok {
			result = CoreWebView2PermissionStateDefault
		}
	}
	_, _, _ = args.vtbl.PutState.Call(
		uintptr(unsafe.Pointer(args)),
		uintptr(result),
	)
	return 0
}

func (e *Chromium) WebResourceRequested(sender *ICoreWebView2, args *ICoreWebView2WebResourceRequestedEventArgs) uintptr {
	req, err := args.GetRequest()
	if err != nil {
		log.Fatal(err)
	}
	if e.WebResourceRequestedCallback != nil {
		e.WebResourceRequestedCallback(req, args)
	}
	return 0
}

func (e *Chromium) AddWebResourceRequestedFilter(filter string, ctx COREWEBVIEW2_WEB_RESOURCE_CONTEXT) {
	err := e.webview.AddWebResourceRequestedFilter(filter, ctx)
	if err != nil {
		log.Fatal(err)
	}
}

func (e *Chromium) Environment() *ICoreWebView2Environment {
	return e.environment
}

// AcceleratorKeyPressed is called when an accelerator key is pressed.
// If the AcceleratorKeyCallback method has been set, it will defer handling of the keypress
// to the callback. That callback returns a bool indicating if the event was handled.
func (e *Chromium) AcceleratorKeyPressed(sender *ICoreWebView2Controller, args *ICoreWebView2AcceleratorKeyPressedEventArgs) uintptr {
	if e.AcceleratorKeyCallback == nil {
		return 0
	}
	eventKind, _ := args.GetKeyEventKind()
	if eventKind == COREWEBVIEW2_KEY_EVENT_KIND_KEY_DOWN ||
		eventKind == COREWEBVIEW2_KEY_EVENT_KIND_SYSTEM_KEY_DOWN {
		virtualKey, _ := args.GetVirtualKey()
		status, _ := args.GetPhysicalKeyStatus()
		if !status.WasKeyDown {
			_ = args.PutHandled(e.AcceleratorKeyCallback(virtualKey))
			return 0
		}
	}
	_ = args.PutHandled(false)
	return 0
}

func (e *Chromium) GetSettings() (*ICoreWebViewSettings, error) {
	return e.webview.GetSettings()
}

func (e *Chromium) GetController() *ICoreWebView2Controller {
	return e.controller
}

func boolToInt(input bool) int {
	if input {
		return 1
	}
	return 0
}

func (e *Chromium) NavigationCompleted(sender *ICoreWebView2, args *ICoreWebView2NavigationCompletedEventArgs) uintptr {
	succeeded, err := args.GetIsSuccess()
	isSuccess := err == nil && succeeded
	if isSuccess {
		e.initOnceScriptsMu.Lock()
		registrations := append([]*initOnceScriptRegistration(nil), e.initOnceScripts...)
		e.initOnceScriptsMu.Unlock()
		for _, registration := range registrations {
			registration.navigationCompleted()
		}
	}
	if e.NavigationCompletedDetailCallback != nil {
		sourceURI := ""
		if sender != nil {
			if src, srcErr := sender.GetSource(); srcErr == nil {
				sourceURI = src
			}
		}
		e.NavigationCompletedDetailCallback(sourceURI, isSuccess)
	}
	if e.NavigationCompletedCallback != nil {
		e.NavigationCompletedCallback(sender, args)
	}
	return 0
}

func (e *Chromium) NavigationStarting(_ *ICoreWebView2, args *ICoreWebView2NavigationStartingEventArgs) uintptr {
	uri, err := args.GetUri()
	if err != nil {
		if e.NavigationStartingCallback != nil {
			_ = args.PutCancel(true)
		}
		return 0
	}
	if !routing.NavigationAllowed(uri, e.NavigationStartingCallback) {
		_ = args.PutCancel(true)
	}
	return 0
}

func (e *Chromium) FrameNavigationStarting(_ *ICoreWebView2Frame, args *ICoreWebView2FrameNavigationStartingEventArgs) uintptr {
	uri, err := args.GetUri()
	if err != nil {
		if e.NavigationStartingCallback != nil {
			_ = args.PutCancel(true)
		}
		return 0
	}
	if !routing.NavigationAllowed(uri, e.NavigationStartingCallback) {
		_ = args.PutCancel(true)
	}
	return 0
}

func (e *Chromium) NewWindowRequested(_ *ICoreWebView2, args *ICoreWebView2NewWindowRequestedEventArgs) uintptr {
	uri, err := args.GetUri()
	if err != nil {
		if e.NewWindowRequestedCallback != nil {
			_ = args.PutHandled(true)
		}
		return 0
	}
	initiated, initErr := args.GetIsUserInitiated()
	if initErr != nil {
		initiated = false
	}
	if routing.NewWindowHandled(uri, initiated, e.NewWindowRequestedCallback) {
		_ = args.PutHandled(true)
	}
	return 0
}

func (e *Chromium) dropInitOnceScriptRegistration(target *initOnceScriptRegistration) {
	e.initOnceScriptsMu.Lock()
	defer e.initOnceScriptsMu.Unlock()
	for index, registration := range e.initOnceScripts {
		if registration == target {
			e.initOnceScripts = append(e.initOnceScripts[:index], e.initOnceScripts[index+1:]...)
			return
		}
	}
}

func (e *Chromium) removeDocumentCreatedScript(scriptID string) error {
	id, err := windows.UTF16PtrFromString(scriptID)
	if err != nil {
		return err
	}
	hresult, _, _ := e.webview.vtbl.RemoveScriptToExecuteOnDocumentCreated.Call(
		uintptr(unsafe.Pointer(e.webview)),
		uintptr(unsafe.Pointer(id)),
	)
	if int32(hresult) < 0 {
		return fmt.Errorf("RemoveScriptToExecuteOnDocumentCreated failed: HRESULT %08x", uint32(hresult))
	}
	return nil
}

func (e *Chromium) NotifyParentWindowPositionChanged() error {
	//It looks like the wndproc function is called before the controller initialization is complete.
	//Because of this the controller is nil
	if e.controller == nil {
		return nil
	}
	return e.controller.NotifyParentWindowPositionChanged()
}

func (e *Chromium) Focus() {
	if e.controller == nil {
		e.focusOnInit = true
		return
	}
	_ = e.controller.MoveFocus(COREWEBVIEW2_MOVE_FOCUS_REASON_PROGRAMMATIC)
}
