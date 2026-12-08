//go:build linux

package desktop

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

const (
	socketFileName    = "desktop.sock"
	socketDirName     = "ipc"
	socketDialTimeout = 2 * time.Second
)

// platformEndpoint 把 state directory 映射成 Unix domain socket 路径。
//
// 优先使用当前图形会话的 XDG_RUNTIME_DIR（0700，session 结束自动清理）；
// 缺失时落到用户 state directory 下的专用 IPC 目录（同样 0700）。回退路径按
// state directory 的规范化绝对路径分层，因此两个 state directory 的 service
// 不会共享同一个 socket。
func platformEndpoint(canonicalStateDir, key string) string {
	if runtimeDir := os.Getenv("XDG_RUNTIME_DIR"); runtimeDir != "" {
		return filepath.Join(runtimeDir, "labex-agent", key, socketFileName)
	}
	return filepath.Join(canonicalStateDir, socketDirName, socketFileName)
}

func platformListen(endpoint string) (net.Listener, error) {
	dir := filepath.Dir(endpoint)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("创建 IPC 目录 %s 失败：%w", dir, err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, fmt.Errorf("收紧 IPC 目录权限 %s 失败：%w", dir, err)
	}

	// 端点已存在时先探测是否仍有存活 listener：只有确认无人监听才回收，
	// 否则会抢走正在运行的 service 的端点，造成两个 service 同时可达。
	if _, err := os.Lstat(endpoint); err == nil {
		if alive, probeErr := endpointHasListener(endpoint); probeErr != nil {
			return nil, probeErr
		} else if alive {
			return nil, fmt.Errorf("IPC 端点 %s 已被运行中的 desktop-service 占用", endpoint)
		}
		if err := os.Remove(endpoint); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("回收残留 IPC 端点 %s 失败：%w", endpoint, err)
		}
	}

	listener, err := net.Listen("unix", endpoint)
	if err != nil {
		return nil, fmt.Errorf("监听 IPC 端点 %s 失败：%w", endpoint, err)
	}
	if err := os.Chmod(endpoint, 0o600); err != nil {
		_ = listener.Close()
		return nil, fmt.Errorf("收紧 IPC socket 权限 %s 失败：%w", endpoint, err)
	}
	return listener, nil
}

func platformDial(ctx context.Context, endpoint string) (net.Conn, error) {
	dialer := net.Dialer{Timeout: socketDialTimeout}
	conn, err := dialer.DialContext(ctx, "unix", endpoint)
	if err == nil {
		return conn, nil
	}
	if notResponding := endpointNotResponding(err); notResponding != nil {
		return nil, notResponding
	}
	switch {
	case errors.Is(err, os.ErrNotExist), errors.Is(err, syscall.ECONNREFUSED), errors.Is(err, syscall.ENOENT):
		return nil, ErrServiceUnavailable
	case errors.Is(err, os.ErrPermission), errors.Is(err, syscall.EACCES), errors.Is(err, syscall.EPERM):
		return nil, ErrServiceAccessDenied
	default:
		// 无法归类的失败不能算「无 service」：那样 launcher 会在端点已有
		// 未知状态对象时另起一个实例。
		return nil, fmt.Errorf("%w：连接 %s 失败：%v", ErrConnectFailed, endpoint, err)
	}
}

// endpointHasListener 判断 socket 路径上是否还有存活 listener。
func endpointHasListener(endpoint string) (bool, error) {
	conn, err := net.DialTimeout("unix", endpoint, socketDialTimeout)
	if err == nil {
		_ = conn.Close()
		return true, nil
	}
	if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ENOENT) || errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM) {
		// 权限被拒说明端点上确有东西在监听，不能当成残留文件回收。
		return true, nil
	}
	return false, fmt.Errorf("探测 IPC 端点 %s 状态失败：%w", endpoint, err)
}
