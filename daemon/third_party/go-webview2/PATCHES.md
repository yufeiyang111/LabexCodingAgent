# Local patches

Forked from `github.com/jchv/go-webview2` at `v0.0.0-20260205173254-56598839c808`.

The upstream module contents, including `LICENSE`, `go.mod`, and `go.sum`, are retained. The project-owned changes are limited to:

- Expose `WebViewOptions.OnNavigationStarting`, `OnNewWindowRequested` (with `userInitiated bool`), and `OnNavigationCompleted` (with source URI and success state), pass them to Chromium, register WebView2 `NavigationStarting`, `FrameNavigationStarting`, `NewWindowRequested`, and `NavigationCompleted` COM events, and keep their handlers strongly referenced for their lifetime. Main-frame and frame navigation share the same URI callback.
- Read each event URI (and `GetIsUserInitiated` for new-window requests); a false navigation callback result sets `PutCancel(true)`, and a true new-window callback result sets `PutHandled(true)`. If reading the URI fails while a navigation/new-window callback is configured, fail closed (`PutCancel(true)` / `PutHandled(true)`). Missing callbacks preserve WebView2 defaults. Callback panics are recovered at the routing decision boundary (navigation is cancelled; new-window request is marked handled when a callback is configured). Both callbacks run synchronously on the WebView2 UI/STA thread and must return promptly.
- Add `WebViewOptions.DisableMessageBridge` to suppress the default `window.external.invoke` document-created script and `WebMessageReceived` handler registration, disable WebView2 `IsWebMessageEnabled`, `AreHostObjectsAllowed`, `IsStatusBarEnabled`, and `AreDefaultScriptDialogsEnabled`, and reject `Bind` calls while disabled. The bridge remains enabled by default for compatibility. Caller-supplied `Init` scripts are unaffected.
- Add `WebView.InitOnce` and `WebView.InitOnceWithCallback`, which register a document-created script, notify completion once WebView2 registers the script, and remove its registration after the first successful navigation. It coordinates the async script-registration completion and navigation event in either order, and handles multiple one-time scripts independently. `Init` behavior is unchanged. The script id returned by `AddScriptToExecuteOnDocumentCreated` is owned by WebView2 and is only read during the callback; the fork does not free it.
- Add `WebView.Focus` to restore, foreground, and focus the existing HWND using Win32 `ShowWindow`, `SetForegroundWindow`, and `SetFocus`. Calls from another thread are posted to the existing UI message loop; the loop and `Destroy` close behavior are unchanged.
- Remove the unconditional ClipboardRead allow and fix `&kind` pointer handling in `PermissionRequested`; clipboard permission is now left at the existing default unless explicitly configured by the caller.
- Add `ICoreWebView2.GetSource` and `ICoreWebView2NewWindowRequestedEventArgs.GetIsUserInitiated`, and validate both `HRESULT` and `ERROR_SUCCESS` on navigation/new-window event args getters/setters.
- Add focused pure routing tests for navigation/popup decisions (including `userInitiated` propagation and panic fail-closed handling) and both `InitOnce` callback orderings, unsuccessful navigation, and removal retry.

The new event-argument vtable layouts follow the WebView2 COM interface method order. No host application code is included. The default JavaScript message bridge remains unchanged unless explicitly disabled. The existing `Init` implementation continues to register persistent pre-document scripts.

The upstream MIT license and copyright notices are preserved in `LICENSE` and source files.
