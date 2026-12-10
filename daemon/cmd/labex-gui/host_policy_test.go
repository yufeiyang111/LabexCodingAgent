package main

import (
	"errors"
	"strings"
	"testing"
)

func TestHostSessionStateBlankThenInitOnceThenLockOutBlank(t *testing.T) {
	const uiOrigin = "http://127.0.0.1:43127"
	const uiURL = "http://127.0.0.1:43127/"
	const token = "boot-token-123"

	var actions []string
	var openedExternal []string
	state := newHostSessionState(hostController{
		navigate: func(target string) {
			actions = append(actions, "navigate:"+target)
		},
		initOnce: func(script string, onReady func(error)) {
			if !strings.Contains(script, token) || !strings.Contains(script, uiOrigin) {
				t.Fatalf("unexpected script passed to InitOnce: %s", script)
			}
			actions = append(actions, "init_once")
			onReady(nil)
		},
		openExternal: func(target string) error {
			openedExternal = append(openedExternal, target)
			return nil
		},
		destroy: func() {
			actions = append(actions, "destroy")
		},
		reportError: func(code, msg string) {
			actions = append(actions, "error:"+code+":"+msg)
		},
	})

	// 收到 bootstrap 前不放行任何页面，包括 about:blank 与外站。
	if state.onNavigationStarting("about:blank") {
		t.Fatal("about:blank must not be allowed before bootstrap sets blank phase")
	}
	if state.onNavigationStarting("https://example.com/") {
		t.Fatal("external navigation must be denied")
	}

	if err := state.startBootstrap(uiOrigin, uiURL, token); err != nil {
		t.Fatalf("startBootstrap: %v", err)
	}
	if state.pendingScript != "" {
		// startBootstrap 仅在 about:blank 完成后才会写入并随后清空 pendingScript。
	}
	// 初始化阶段允许一次 about:blank。
	if !state.onNavigationStarting("about:blank") {
		t.Fatal("initial about:blank must be allowed after startBootstrap")
	}
	// 非预期的 stray NavigationCompleted（uiURL 为空/阶段不匹配）不提前消费。
	state.onNavigationCompleted("about:blank", true)

	// about:blank 完成后必须锁死后续 about:blank，并已注册一次脚本再导航 uiURL。
	if state.onNavigationStarting("about:blank") {
		t.Fatal("subsequent about:blank must be rejected after initial blank completed")
	}
	if state.pendingScript != "" {
		t.Fatal("pendingScript must be cleared once handed to InitOnce")
	}
	wantActions := []string{
		"navigate:about:blank",
		"init_once",
		"navigate:" + uiURL,
	}
	if strings.Join(actions, ",") != strings.Join(wantActions, ",") {
		t.Fatalf("actions = %v, want %v", actions, wantActions)
	}

	// 同源 UI 主页与子路径放行；外站、localhost 别名、query、scheme 一律拒绝。
	if !state.onNavigationStarting(uiURL) || !state.onNavigationStarting(uiOrigin+"/api/status") {
		t.Fatal("same exact UI origin navigation must be allowed")
	}
	for _, blocked := range []string{
		"http://localhost:43127/",
		"http://127.0.0.1:43999/",
		"https://example.com/",
		uiURL + "?token=leak",
		"file:///C:/Windows/win.ini",
	} {
		if state.onNavigationStarting(blocked) {
			t.Fatalf("navigation to %q must be cancelled", blocked)
		}
	}

	// 弹窗策略：
	// 1. 用户触发外链 HTTP(S) -> 系统浏览器打开并标记 handled。
	if !state.onNewWindowRequested("https://github.com/Labex", true) {
		t.Fatal("external user-initiated popup must be marked handled")
	}
	if len(openedExternal) != 1 || openedExternal[0] != "https://github.com/Labex" {
		t.Fatalf("openedExternal = %v, want github url", openedExternal)
	}
	// 2. 非用户触发（脚本）外链弹窗 -> 仅拦截，绝不拉起系统浏览器。
	if !state.onNewWindowRequested("https://evil.example/", false) {
		t.Fatal("non-user popup must still be marked handled so WebView2 does not spawn window")
	}
	if len(openedExternal) != 1 {
		t.Fatalf("non-user popup must not open external browser, got %v", openedExternal)
	}
	// 3. 危险协议即便用户点击也只拦截。
	if !state.onNewWindowRequested("ms-settings:privacy", true) || !state.onNewWindowRequested("file:///C:/a", true) {
		t.Fatal("non-http popup schemes must be marked handled without opening browser")
	}
	if len(openedExternal) != 1 {
		t.Fatalf("dangerous schemes must not open external browser, got %v", openedExternal)
	}
	// 4. 用户点击同源弹窗 -> 在当前窗口导航并标记 handled。
	if !state.onNewWindowRequested(uiOrigin+"/panel", true) {
		t.Fatal("same-origin user popup must be marked handled")
	}
	if actions[len(actions)-1] != "navigate:"+uiOrigin+"/panel" {
		t.Fatalf("expected same-origin popup to navigate current window, actions=%v", actions)
	}
}

func TestHostSessionStateInitOnceErrorReportsErrorAndDestroysWindow(t *testing.T) {
	var actions []string
	state := newHostSessionState(hostController{
		navigate: func(target string) { actions = append(actions, "navigate:"+target) },
		initOnce: func(_ string, onReady func(error)) {
			onReady(errors.New("com initOnce failed"))
		},
		destroy:     func() { actions = append(actions, "destroy") },
		reportError: func(code, msg string) { actions = append(actions, "error:"+code+":"+msg) },
	})
	if err := state.startBootstrap("http://127.0.0.1:43127", "http://127.0.0.1:43127/", "tok"); err != nil {
		t.Fatal(err)
	}
	_ = state.onNavigationStarting("about:blank")
	state.onNavigationCompleted("about:blank", true)

	got := strings.Join(actions, "|")
	if !strings.Contains(got, "error:bootstrap_script_failed:") || !strings.Contains(got, "destroy") {
		t.Fatalf("expected error + destroy on InitOnce failure, got %q", got)
	}
	if strings.Contains(got, "navigate:http://127.0.0.1:43127/") {
		t.Fatalf("UI URL must not navigate when InitOnce registration fails: %q", got)
	}
}
