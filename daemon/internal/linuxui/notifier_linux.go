//go:build linux

package linuxui

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

// NotifyDesktopError 尽最大努力通过桌面通知展示可操作错误；无可用通知服务时静默跳过，保留 stderr/退出码兜底。
func NotifyDesktopError(ctx context.Context, title, body string) {
	if CheckGraphicalSession(os.Getenv) != nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	notifyCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	if path, err := exec.LookPath("notify-send"); err == nil && path != "" {
		cmd := exec.CommandContext(notifyCtx, path, "--app-name=LabexAgent", "--urgency=critical", "--", title, body)
		if cmd.Run() == nil {
			return
		}
	}

	if strings.TrimSpace(os.Getenv("DBUS_SESSION_BUS_ADDRESS")) == "" {
		return
	}
	conn, err := dbus.ConnectSessionBus(dbus.WithContext(notifyCtx))
	if err != nil {
		return
	}
	defer func() { _ = conn.Close() }()

	obj := conn.Object("org.freedesktop.Notifications", "/org/freedesktop/Notifications")
	call := obj.CallWithContext(
		notifyCtx,
		"org.freedesktop.Notifications.Notify",
		0,
		"LabexAgent",
		uint32(0),
		"labex-agent",
		title,
		body,
		[]string{},
		map[string]dbus.Variant{},
		int32(8000),
	)
	_ = call.Err
}
