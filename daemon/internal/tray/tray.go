// 唯一职责：编排本地只读 HTTP UI 与平台托盘宿主生命周期，实现优雅启停。
package tray

import (
	"context"
	"fmt"
	"runtime"
)

// Host 定义特定平台托盘或本地界面宿主的行为契约。
type Host interface {
	Run(ctx context.Context, hub *StateHub, ctrl *Controller) error
}

// Runner 串联状态刷新、本地只读 UI 服务器与平台托盘宿主。
type Runner struct {
	Host Host
	// UIOptions configures an embedded HTTP UI; nil preserves the read-only legacy mode.
	UIOptions *UIServerOptions
	// OnUIReady is called after the HTTP UI starts and receives its root URL.
	OnUIReady func(string) error
}

// EnsurePlatformSupported 按规划 NG-08 与 NFR-COMP-01 检查当前平台支持范围（Windows / Linux）。
func EnsurePlatformSupported() error {
	switch runtime.GOOS {
	case "windows", "linux":
		return nil
	default:
		return fmt.Errorf("tray and local UI are not supported on %s; macOS support is deferred (NG-08)", runtime.GOOS)
	}
}

// Run 启动本地只读 HTTP UI 并运行平台托盘宿主，直到 ctx 取消或宿主主动退出。
func (r *Runner) Run(ctx context.Context, hub *StateHub, ctrl *Controller) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := EnsurePlatformSupported(); err != nil {
		return err
	}
	if hub == nil {
		return fmt.Errorf("tray StateHub is required")
	}
	if ctrl == nil {
		return fmt.Errorf("tray Controller is required")
	}

	hub.RefreshFromSources()
	uiOptions := UIServerOptions{}
	if r.UIOptions != nil {
		uiOptions = *r.UIOptions
	}
	server, err := StartUIServerWithOptions(hub, uiOptions)
	if err != nil {
		return err
	}
	hub.SetDashboardURL(server.URL())
	if r.OnUIReady != nil {
		if err := r.OnUIReady(server.URL()); err != nil {
			_ = server.Shutdown(context.Background())
			return err
		}
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), DefaultHTTPShutdownTimeout)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()

	host := r.Host
	if host == nil {
		host = newDefaultHost(false)
	}
	return host.Run(ctx, hub, ctrl)
}
