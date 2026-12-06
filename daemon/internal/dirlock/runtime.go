package dirlock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// ErrRuntimeLocked 表示同一 state directory 的 daemon runtime 已被另一个持有者占用。
//
// 与 ErrDirectoryLocked 分开：目录锁回答"这条 workspace 绑定目录有没有别人在同步"，
// runtime 锁回答"这台机器上有没有已经在跑的 daemon runtime"。两者互不替代。
var ErrRuntimeLocked = errors.New("本机已有另一个 daemon 进程在运行")

// runtimeLockFileName 是 daemon-wide runtime 锁的固定文件名。
//
// 故意不经过 LockFileName：那个函数按 {device_id, canonicalPath} 求摘要，
// 而 runtime 锁是整个 state directory 唯一的，不带任何设备或工作区键。
const runtimeLockFileName = "runtime.lock"

// RuntimeLock 代表对某个 state directory 的 daemon-wide runtime 排他锁。
//
// 它只复用 acquireOSFileLock 这个 OS 原语（Unix flock / Windows FILE_SHARE_NONE），
// 不引入第二套平台实现；进程崩溃时内核关闭句柄即自动释放，因此不需要 PID 文件。
type RuntimeLock struct {
	LockFile  string
	releaseFn func() error

	mu     sync.Mutex
	closed bool
}

// reserveProcessLockPath 在进程内登记一个锁路径；同一进程内重复申请返回 false。
func reserveProcessLockPath(lockPath string) bool {
	processMu.Lock()
	defer processMu.Unlock()
	if _, busy := processLocks[lockPath]; busy {
		return false
	}
	processLocks[lockPath] = struct{}{}
	return true
}

func releaseProcessLockPath(lockPath string) {
	processMu.Lock()
	delete(processLocks, lockPath)
	processMu.Unlock()
}

// AcquireRuntime 申请并持有 state directory 的 daemon-wide runtime 排他锁。
//
// run、run --tray、tray 与 desktop-service 共用这一把锁，保证同一 state directory
// 只有一个 daemon runtime；pair / status / unpair 是一次性命令，不持有它。
func AcquireRuntime(stateDir string) (*RuntimeLock, error) {
	if stateDir == "" {
		return nil, errors.New("dirlock stateDir 不能为空")
	}
	locksDir := filepath.Join(stateDir, "locks")
	if err := os.MkdirAll(locksDir, 0o700); err != nil {
		return nil, fmt.Errorf("创建锁目录 %s 失败：%w", locksDir, err)
	}
	lockPath := filepath.Join(locksDir, runtimeLockFileName)

	if !reserveProcessLockPath(lockPath) {
		return nil, fmt.Errorf("%w：runtime 锁 %s 已在当前进程内持有", ErrRuntimeLocked, lockPath)
	}

	releaseOS, osErr := acquireOSFileLock(lockPath)
	if osErr != nil {
		releaseProcessLockPath(lockPath)
		return nil, fmt.Errorf("%w：无法取得 runtime 锁（锁文件 %s）：%v", ErrRuntimeLocked, lockPath, osErr)
	}

	return &RuntimeLock{LockFile: lockPath, releaseFn: releaseOS}, nil
}

// Unlock 释放 runtime 锁；可重复调用。
func (l *RuntimeLock) Unlock() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil
	}
	l.closed = true
	releaseFn := l.releaseFn
	lockFile := l.LockFile
	l.mu.Unlock()

	var releaseErr error
	if releaseFn != nil {
		releaseErr = releaseFn()
	}
	releaseProcessLockPath(lockFile)
	return releaseErr
}
