package dirlock

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	runtimeLockHelperEnv = "LABEX_RUNTIME_LOCK_HELPER"
	runtimeLockStateEnv  = "LABEX_RUNTIME_LOCK_STATE"
)

// TestHelperHoldRuntimeLock 作为子进程入口：持有 daemon-wide runtime 锁直到 stdin 关闭，
// 用于验证 runtime 锁的真实跨进程互斥与异常退出释放。
func TestHelperHoldRuntimeLock(t *testing.T) {
	if os.Getenv(runtimeLockHelperEnv) != "1" {
		return
	}
	lock, err := AcquireRuntime(os.Getenv(runtimeLockStateEnv))
	if err != nil {
		fmt.Fprintf(os.Stderr, "ERR:%v\n", err)
		os.Exit(2)
	}
	fmt.Println("LOCKED")
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
	}
	_ = lock.Unlock()
}

func startRuntimeLockHelper(t *testing.T, stateDir string) (*exec.Cmd, func()) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperHoldRuntimeLock$")
	cmd.Env = append(os.Environ(),
		runtimeLockHelperEnv+"=1",
		runtimeLockStateEnv+"="+stateDir,
	)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("启动 runtime 锁子进程失败：%v", err)
	}
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || !strings.Contains(line, "LOCKED") {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("子进程未成功获得 runtime 锁：%q, err=%v", line, err)
	}
	stop := func() {
		_ = stdin.Close()
		_ = cmd.Wait()
	}
	return cmd, stop
}

func TestAcquireRuntimeRejectsSecondAcquireInSameProcessAndReleasesOnUnlock(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")

	first, err := AcquireRuntime(stateDir)
	if err != nil {
		t.Fatalf("首次 AcquireRuntime 应成功：%v", err)
	}

	second, err := AcquireRuntime(stateDir)
	if !errors.Is(err, ErrRuntimeLocked) {
		t.Fatalf("同进程第二次 AcquireRuntime 必须返回 ErrRuntimeLocked，实际：%v", err)
	}
	if second != nil {
		t.Fatal("被拒绝的 AcquireRuntime 不得返回锁句柄")
	}

	if err := first.Unlock(); err != nil {
		t.Fatalf("Unlock 失败：%v", err)
	}
	// Unlock 必须可重复调用且不报错。
	if err := first.Unlock(); err != nil {
		t.Fatalf("重复 Unlock 应为幂等空操作：%v", err)
	}

	reacquired, err := AcquireRuntime(stateDir)
	if err != nil {
		t.Fatalf("Unlock 后应可重新取得 runtime 锁：%v", err)
	}
	if err := reacquired.Unlock(); err != nil {
		t.Fatalf("Unlock 重新取得的锁失败：%v", err)
	}
}

func TestAcquireRuntimeFailsClosedOnEmptyStateDir(t *testing.T) {
	if _, err := AcquireRuntime(""); err == nil {
		t.Fatal("空 stateDir 必须报错而不是静默加锁")
	}
}

func TestAcquireRuntimeUsesDedicatedLockFileWithoutDeviceOrWorkspaceKey(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	lock, err := AcquireRuntime(stateDir)
	if err != nil {
		t.Fatalf("AcquireRuntime: %v", err)
	}
	defer func() { _ = lock.Unlock() }()

	if filepath.Dir(lock.LockFile) != filepath.Join(stateDir, "locks") {
		t.Fatalf("runtime 锁文件必须位于 stateDir/locks，实际：%s", lock.LockFile)
	}
	if got := filepath.Base(lock.LockFile); got != runtimeLockFileName {
		t.Fatalf("runtime 锁文件名必须是固定的 %s，实际：%s", runtimeLockFileName, got)
	}
	if strings.HasSuffix(lock.LockFile, LockFileName("dev-1", "d:\\work")) {
		t.Fatal("runtime 锁不得复用 {device_id, canonicalPath} 锁文件名")
	}
}

func TestRuntimeLockAndDirectoryLockAreIndependent(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	workspace := filepath.Join(root, "workspace")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}

	runtimeLock, err := AcquireRuntime(stateDir)
	if err != nil {
		t.Fatalf("AcquireRuntime: %v", err)
	}
	defer func() { _ = runtimeLock.Unlock() }()

	// 持有 runtime 锁不得妨碍按 {device_id, dir} 申请目录锁。
	dirLock, err := Acquire(stateDir, "dev-1", workspace)
	if err != nil {
		t.Fatalf("持有 runtime 锁时目录锁应可独立取得：%v", err)
	}

	// 反向：持有目录锁不得妨碍 runtime 锁（此处验证同一进程内两者互不占用进程内锁表）。
	if err := dirLock.Unlock(); err != nil {
		t.Fatalf("目录锁 Unlock 失败：%v", err)
	}

	dirLock2, err := Acquire(stateDir, "dev-1", workspace)
	if err != nil {
		t.Fatalf("目录锁释放后应可重新取得：%v", err)
	}
	defer func() { _ = dirLock2.Unlock() }()

	if _, err := AcquireRuntime(stateDir); !errors.Is(err, ErrRuntimeLocked) {
		t.Fatalf("runtime 锁仍应被持有，实际：%v", err)
	}
}

func TestAcquireRuntimeCrossProcessExclusiveAndDifferentStateDirParallel(t *testing.T) {
	stateDirA := filepath.Join(t.TempDir(), "state-a")
	stateDirB := filepath.Join(t.TempDir(), "state-b")

	_, stop := startRuntimeLockHelper(t, stateDirA)
	defer stop()

	if _, err := AcquireRuntime(stateDirA); !errors.Is(err, ErrRuntimeLocked) {
		t.Fatalf("另一个进程持有 runtime 锁时必须返回 ErrRuntimeLocked，实际：%v", err)
	}

	other, err := AcquireRuntime(stateDirB)
	if err != nil {
		t.Fatalf("不同 state directory 应可并行持有 runtime 锁：%v", err)
	}
	if err := other.Unlock(); err != nil {
		t.Fatalf("Unlock 失败：%v", err)
	}
}

func TestAcquireRuntimeReleasedAfterHolderExitsNormally(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")

	_, stop := startRuntimeLockHelper(t, stateDir)
	stop()

	lock, err := AcquireRuntime(stateDir)
	if err != nil {
		t.Fatalf("持有者正常退出后 runtime 锁应自动释放：%v", err)
	}
	if err := lock.Unlock(); err != nil {
		t.Fatalf("Unlock 失败：%v", err)
	}
}

func TestAcquireRuntimeReleasedAfterAbnormalExit(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")

	cmd, _ := startRuntimeLockHelper(t, stateDir)
	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("Kill 子进程失败：%v", err)
	}
	_ = cmd.Wait()

	// 磁盘上的 runtime.lock 仍在，但内核句柄随进程终止关闭，锁必须立即可得。
	if _, statErr := os.Stat(filepath.Join(stateDir, "locks", runtimeLockFileName)); statErr != nil {
		t.Fatalf("异常退出后锁文件应仍存在（证明不是靠删除文件解锁）：%v", statErr)
	}
	lock, err := AcquireRuntime(stateDir)
	if err != nil {
		t.Fatalf("持有者被强杀后 runtime 锁必须由 OS 自动释放：%v", err)
	}
	if err := lock.Unlock(); err != nil {
		t.Fatalf("Unlock 失败：%v", err)
	}
}
