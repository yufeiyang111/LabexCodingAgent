package dirlock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// ErrDirectoryLocked 表示目标 {device_id, canonicalPath} 已被另一个运行中的 daemon 占用。
var ErrDirectoryLocked = errors.New("本地目录已被另一个 daemon 进程锁定")

// Lock 代表对某个 {device_id, canonicalPath} 持有的排他 OS 文件锁。
type Lock struct {
	DeviceID      string
	CanonicalPath string
	LockFile      string
	releaseFn     func() error

	mu     sync.Mutex
	closed bool
}

// LockSet 持有一个 daemon 实例为其全部绑定目录申请的排他锁集合。
type LockSet struct {
	locks []*Lock
}

var (
	processMu    sync.Mutex
	processLocks = make(map[string]struct{})
)

// Acquire 为 {deviceID, dirPath} 申请并持有磁盘排他文件锁（FR-T-08 跨进程防并发）。
func Acquire(stateDir, deviceID, dirPath string) (*Lock, error) {
	if stateDir == "" {
		return nil, errors.New("dirlock stateDir 不能为空")
	}
	canonical, err := Canonicalize(dirPath)
	if err != nil {
		return nil, err
	}
	locksDir := filepath.Join(stateDir, "locks")
	if err := os.MkdirAll(locksDir, 0o700); err != nil {
		return nil, fmt.Errorf("创建锁目录 %s 失败：%w", locksDir, err)
	}
	lockPath := filepath.Join(locksDir, LockFileName(deviceID, canonical))

	processMu.Lock()
	if _, busy := processLocks[lockPath]; busy {
		processMu.Unlock()
		return nil, fmt.Errorf("%w：设备 %s 的目录 %s 已在当前进程内持有锁",
			ErrDirectoryLocked, deviceID, canonical)
	}
	processLocks[lockPath] = struct{}{}
	processMu.Unlock()

	releaseOS, osErr := acquireOSFileLock(lockPath)
	if osErr != nil {
		processMu.Lock()
		delete(processLocks, lockPath)
		processMu.Unlock()
		return nil, fmt.Errorf("%w：设备 %s 的目录 %s 无法加锁（锁文件 %s）：%v",
			ErrDirectoryLocked, deviceID, canonical, lockPath, osErr)
	}

	return &Lock{
		DeviceID:      deviceID,
		CanonicalPath: canonical,
		LockFile:      lockPath,
		releaseFn:     releaseOS,
	}, nil
}

// Unlock 释放当前目录锁；可重复调用。
func (l *Lock) Unlock() error {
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

	processMu.Lock()
	delete(processLocks, lockFile)
	processMu.Unlock()
	return releaseErr
}

// AcquireAll 为全部绑定目录按全有或全无语义加锁；任意一项失败即立刻回滚已持有的锁。
func AcquireAll(stateDir, deviceID string, bindings []BindingRef) (*LockSet, error) {
	if err := DetectDuplicates(bindings); err != nil {
		return nil, err
	}
	set := &LockSet{locks: make([]*Lock, 0, len(bindings))}
	for _, binding := range bindings {
		lock, err := Acquire(stateDir, deviceID, binding.LocalPath)
		if err != nil {
			_ = set.Unlock()
			return nil, fmt.Errorf("project %d（%s）：%w", binding.ProjectID, binding.LocalPath, err)
		}
		set.locks = append(set.locks, lock)
	}
	return set, nil
}

// Unlock 释放集合中的全部锁。
func (s *LockSet) Unlock() error {
	if s == nil {
		return nil
	}
	var firstErr error
	for _, lock := range s.locks {
		if err := lock.Unlock(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	s.locks = nil
	return firstErr
}
