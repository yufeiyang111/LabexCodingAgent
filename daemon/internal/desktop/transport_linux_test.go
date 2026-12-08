//go:build linux

package desktop

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// TestUnixSocketDirectoryAndFileAreOwnerOnly 验证目录 0700、socket 0600。
func TestUnixSocketDirectoryAndFileAreOwnerOnly(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "")
	stateDir := t.TempDir()
	endpoint := Endpoint(stateDir)

	listener, err := Listen(endpoint)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer func() { _ = listener.Close() }()

	dirInfo, err := os.Stat(filepath.Dir(endpoint))
	if err != nil {
		t.Fatalf("stat IPC 目录：%v", err)
	}
	if perm := dirInfo.Mode().Perm(); perm != 0o700 {
		t.Fatalf("IPC 目录权限必须是 0700，实际 %04o", perm)
	}

	sockInfo, err := os.Stat(endpoint)
	if err != nil {
		t.Fatalf("stat socket：%v", err)
	}
	if perm := sockInfo.Mode().Perm(); perm != 0o600 {
		t.Fatalf("IPC socket 权限必须是 0600，实际 %04o", perm)
	}
}

func TestUnixSocketEndpointUsesXDG_RUNTIME_DIRWhenPresent(t *testing.T) {
	runtimeDir := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", runtimeDir)

	endpoint := Endpoint(t.TempDir())
	if filepath.Dir(filepath.Dir(endpoint)) != filepath.Join(runtimeDir, "labex-agent") {
		t.Fatalf("有 XDG_RUNTIME_DIR 时 socket 必须在其中，实际：%s", endpoint)
	}
}

// TestListenReclaimsStaleSocketLeftByCrashedService 验证崩溃遗留的 socket
// 节点可被回收。
//
// 不能靠「正常 Close 后文件还在」来构造：Linux 的 net.UnixListener 在
// Close 时会删除自己创建的 socket 文件，只有进程异常终止才会留下残留。
// 这里手工创建一个无人监听的 socket 节点来模拟崩溃残留。
func TestListenReclaimsStaleSocketLeftByCrashedService(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "")
	endpoint := Endpoint(t.TempDir())

	if err := os.MkdirAll(filepath.Dir(endpoint), 0o700); err != nil {
		t.Fatalf("创建 IPC 目录：%v", err)
	}
	stale, err := net.Listen("unix", endpoint)
	if err != nil {
		t.Fatalf("创建残留 socket：%v", err)
	}
	// 用 UnixListener 的 SetUnlinkOnClose(false) 模拟「进程崩溃后文件留下」。
	if ul, ok := stale.(*net.UnixListener); ok {
		ul.SetUnlinkOnClose(false)
	}
	if err := stale.Close(); err != nil {
		t.Fatalf("Close 残留 listener：%v", err)
	}
	if _, err := os.Stat(endpoint); err != nil {
		t.Fatalf("残留 socket 节点必须存在（用于验证回收路径）：%v", err)
	}

	reclaimed, err := Listen(endpoint)
	if err != nil {
		t.Fatalf("残留 socket 必须可被回收（不能要求用户手工清理）：%v", err)
	}
	if err := reclaimed.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

// TestDialReportsAccessDeniedWhenSocketUnreachable 验证被拒绝访问时不会退化为
// 「无 service」：后者会让 launcher 另起一个实例。
func TestDialReportsAccessDeniedWhenSocketUnreachable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root 不受文件权限限制，无法构造 EACCES")
	}
	t.Setenv("XDG_RUNTIME_DIR", "")
	endpoint := Endpoint(t.TempDir())

	listener, err := Listen(endpoint)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer func() { _ = listener.Close() }()

	if err := os.Chmod(filepath.Dir(endpoint), 0o000); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Dir(endpoint), 0o700) })

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err = Dial(ctx, endpoint)
	if !errors.Is(err, ErrServiceAccessDenied) && !errors.Is(err, syscall.ENOENT) {
		t.Fatalf("权限被拒必须返回 ErrServiceAccessDenied，实际：%v", err)
	}
	if errors.Is(err, ErrServiceUnavailable) {
		t.Fatalf("权限被拒不得判定为「无 service」：%v", err)
	}
}
