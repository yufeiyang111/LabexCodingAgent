//go:build windows

package main

import (
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/jchv/go-webview2"
	"github.com/jchv/go-webview2/webviewloader"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

func runHost() error {
	ctrlIn := os.Stdin
	ctrlOut := os.Stdout
	// 防止任何第三方库/标准库误写 stdout 污染定长控制帧。
	os.Stdout = os.Stderr
	log.SetOutput(os.Stderr)

	var writeMu sync.Mutex
	sendEvent := func(msg desktop.HostMessage) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return desktop.WriteHostFrame(ctrlOut, msg)
	}

	ver, verErr := webviewloader.GetInstalledVersion()
	if verErr != nil || strings.TrimSpace(ver) == "" {
		msg := "未检测到 Microsoft Edge WebView2 Runtime，请使用快捷方式或安装程序完成 Runtime 安装后重试"
		if verErr != nil {
			msg = fmt.Sprintf("检测 WebView2 Runtime 失败：%v", verErr)
		}
		_ = sendEvent(desktop.HostMessage{
			Type:    desktop.HostEventError,
			Code:    "runtime_missing",
			Message: msg,
		})
		return errors.New(msg)
	}

	var w webview2.WebView
	launcher := tray.OSLauncher{}
	state := newHostSessionState(hostController{
		navigate: func(target string) {
			if w != nil {
				w.Navigate(target)
			}
		},
		initOnce: func(script string, onReady func(error)) {
			if w != nil {
				w.InitOnceWithCallback(script, onReady)
			}
		},
		openExternal: func(target string) error {
			return launcher.OpenURL(target)
		},
		destroy: func() {
			if w != nil {
				w.Destroy()
			}
		},
		reportError: func(code, message string) {
			_ = sendEvent(desktop.HostMessage{
				Type:    desktop.HostEventError,
				Code:    code,
				Message: message,
			})
		},
	})

	// 窗口尺寸按当前 DPI 换算成物理像素：CreateWindowExW 在 Per-Monitor 感知下
	// 接收的是物理像素，而 960x700 是逻辑尺寸。150% 缩放时不换算，窗口会只有
	// 960x700 物理像素，显示成 640x467。
	scale := dpiScaleFactor()
	w = webview2.NewWithOptions(webview2.WebViewOptions{
		Debug:                 false,
		AutoFocus:             true,
		DisableMessageBridge:  true,
		DataPath:              defaultWebViewDataPath(),
		OnNavigationStarting:  state.onNavigationStarting,
		OnNewWindowRequested:  state.onNewWindowRequested,
		OnNavigationCompleted: state.onNavigationCompleted,
		WindowOptions: webview2.WindowOptions{
			Title:  "LabexAgent",
			Width:  uint(math.Round(960 * scale)),
			Height: uint(math.Round(700 * scale)),
			Center: true,
		},
	})
	if w == nil {
		msg := "初始化 WebView2 窗口失败"
		_ = sendEvent(desktop.HostMessage{Type: desktop.HostEventError, Code: "webview_init_failed", Message: msg})
		return errors.New(msg)
	}
	applyWindowIcon(w.Window())

	if err := sendEvent(desktop.HostMessage{Type: desktop.HostEventReady}); err != nil {
		w.Dispatch(func() { w.Destroy() })
		w.Run()
		return err
	}

	go readHostCommands(ctrlIn, w, state, sendEvent)
	w.Run()
	return nil
}

func readHostCommands(ctrlIn io.Reader, w webview2.WebView, state *hostSessionState, sendEvent func(desktop.HostMessage) error) {
	for {
		msg, err := desktop.ReadHostFrame(ctrlIn)
		if err != nil {
			log.Printf("[host] control pipe read failed: %v", err)
			w.Dispatch(func() { w.Destroy() })
			return
		}
		switch msg.Type {
		case desktop.HostCommandBootstrap:
			origin := msg.Origin
			targetURL := msg.URL
			token := msg.Token
			msg.Token = ""
			// Dispatch 只把闭包排入 UI 线程队列并立即返回，token 必须由闭包
			// 自己用完再清空；在这里提前清空会让闭包读到空 token。
			w.Dispatch(func() {
				err := state.startBootstrap(origin, targetURL, token)
				token = ""
				if err != nil {
					_ = sendEvent(desktop.HostMessage{
						Type:    desktop.HostEventError,
						Code:    "invalid_bootstrap",
						Message: err.Error(),
					})
					w.Destroy()
				}
			})
		case desktop.HostCommandActivate:
			w.Dispatch(func() { w.Focus() })
		case desktop.HostCommandShutdown:
			w.Dispatch(func() { w.Destroy() })
			return
		}
	}
}

func defaultWebViewDataPath() string {
	// ui-profile 跟着 state dir 走：安装器换存储位置后，WebView2 的缓存与
	// 站点数据不该还留在旧的 %LOCALAPPDATA% 里。
	if base := device.DefaultStateDir(); base != "" {
		return filepath.Join(base, "ui-profile")
	}
	base := strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
	if base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "LabexAgent", "ui-profile")
}
