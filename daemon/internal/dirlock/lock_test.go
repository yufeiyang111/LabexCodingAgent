package dirlock

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestHelperHoldDirLock 作为子进程入口：持有真实 OS 排他目录锁直到 stdin 关闭，用于验证跨进程互斥。
func TestHelperHoldDirLock(t *testing.T) {
	if os.Getenv("LABEX_DIRLOCK_HELPER") != "1" {
		return
	}
	stateDir := os.Getenv("LABEX_DIRLOCK_STATE")
	deviceID := os.Getenv("LABEX_DIRLOCK_DEVICE")
	targetDir := os.Getenv("LABEX_DIRLOCK_TARGET")

	lock, err := Acquire(stateDir, deviceID, targetDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ERR:%v\n", err)
		os.Exit(2)
	}
	fmt.Println("LOCKED")
	// 等待父进程关闭 stdin 再体面退出释放锁。
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
	}
	_ = lock.Unlock()
}

func TestCanonicalizeNormalizesCaseDotAndTrailingSeparator(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "ProjectDir")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	c1, err := Canonicalize(target)
	if err != nil {
		t.Fatal(err)
	}
	c2, err := Canonicalize(target + string(os.PathSeparator) + "." + string(os.PathSeparator))
	if err != nil {
		t.Fatal(err)
	}
	if c1 != c2 {
		t.Fatalf("带 . 与末尾分隔符的规范路径必须一致：got %q vs %q", c1, c2)
	}
	if runtime.GOOS == "windows" {
		upper := strings.ToUpper(target) + "\\"
		c3, err := Canonicalize(upper)
		if err != nil {
			t.Fatal(err)
		}
		if c1 != c3 {
			t.Fatalf("Windows 大小写不敏感路径规范化不一致：%q vs %q", c1, c3)
		}
	} else {
		// Linux / Unix 必须保持路径大小写敏感：不同大小写是不同物理目录。
		lower := filepath.Join(base, "projectdir")
		if err := os.MkdirAll(lower, 0o755); err != nil {
			t.Fatal(err)
		}
		cLower, err := Canonicalize(lower)
		if err != nil {
			t.Fatal(err)
		}
		if c1 == cLower {
			t.Fatalf("Linux 下不同大小写路径不得折叠为同一规范路径：%q vs %q", c1, cLower)
		}
		if err := DetectDuplicates([]BindingRef{
			{ProjectID: 42, LocalPath: target},
			{ProjectID: 43, LocalPath: lower},
		}); err != nil {
			t.Fatalf("Linux 下不同大小写目录应允许同时绑定：%v", err)
		}
	}
}

func TestDetectDuplicatesRejectsSameDirectoryWithBothProjectIDs(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "shared")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	variant := dir + string(os.PathSeparator) + "."
	if runtime.GOOS == "windows" {
		variant = strings.ToUpper(dir) + "\\"
	}
	err := DetectDuplicates([]BindingRef{
		{ProjectID: 42, LocalPath: dir},
		{ProjectID: 43, LocalPath: variant},
	})
	if err == nil {
		t.Fatal("两个 project 绑定同一目录必须被拒绝")
	}
	msg := err.Error()
	if !strings.Contains(msg, "42") || !strings.Contains(msg, "43") {
		t.Fatalf("报错必须同时指出冲突的两个 projectId，实际：%s", msg)
	}
}

func TestAcquireAllSupportsDistinctDirectoriesConcurrently(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	dirA := filepath.Join(root, "ws-a")
	dirB := filepath.Join(root, "ws-b")

	set, err := AcquireAll(stateDir, "dev-1", []BindingRef{
		{ProjectID: 42, LocalPath: dirA},
		{ProjectID: 43, LocalPath: dirB},
	})
	if err != nil {
		t.Fatalf("绑定两个不同目录应全部加锁成功，实际失败：%v", err)
	}
	if err := set.Unlock(); err != nil {
		t.Fatalf("Unlock 失败：%v", err)
	}
}

func TestCrossProcessExclusiveLockBlocksSecondDaemonAndAllowsDifferentDeviceOrDir(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	dirA := filepath.Join(root, "workspace-a")
	dirB := filepath.Join(root, "workspace-b")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(os.Args[0], "-test.run=TestHelperHoldDirLock")
	cmd.Env = append(os.Environ(),
		"LABEX_DIRLOCK_HELPER=1",
		"LABEX_DIRLOCK_STATE="+stateDir,
		"LABEX_DIRLOCK_DEVICE=dev-1",
		"LABEX_DIRLOCK_TARGET="+dirA,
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
		t.Fatalf("启动子进程失败：%v", err)
	}
	defer func() {
		_ = stdin.Close()
		_ = cmd.Wait()
	}()

	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || !strings.Contains(line, "LOCKED") {
		t.Fatalf("子进程未成功获得目录锁：%q, err=%v", line, err)
	}

	// 1. 同一 {device_id, dirA} 的第二个进程调用（规范等价路径）必须报错
	altDirA := dirA + string(os.PathSeparator) + "."
	if runtime.GOOS == "windows" {
		altDirA = strings.ToUpper(dirA) + "\\"
	}
	_, lockErr := Acquire(stateDir, "dev-1", altDirA)
	if !errors.Is(lockErr, ErrDirectoryLocked) {
		t.Fatalf("同 {device_id, dir} 必须被跨进程锁拒绝，实际：%v", lockErr)
	}

	// 2. 相同 device_id 但不同目录 dirB 可以正常加锁并存
	lockB, err := Acquire(stateDir, "dev-1", dirB)
	if err != nil {
		t.Fatalf("不同目录应允许并发持有锁，实际失败：%v", err)
	}
	_ = lockB.Unlock()

	// 3. 锁文件必须存放在 stateDir/locks，不得污染目标同步工作目录
	for _, dir := range []string{dirA, dirB} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if strings.HasSuffix(entry.Name(), ".lock") {
				t.Fatalf("目标目录 %s 被锁文件 %s 污染", dir, entry.Name())
			}
		}
	}

	// 4. 相同目录但不同 device_id 也不互相阻塞（锁键 = {device_id, dir}）
	lockOtherDev, err := Acquire(stateDir, "dev-2", dirA)
	if err != nil {
		t.Fatalf("不同 device_id 不应阻塞，实际失败：%v", err)
	}
	_ = lockOtherDev.Unlock()

	// 5. 子进程退出释放后，原 {dev-1, dirA} 可以重新加锁成功
	_ = stdin.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("子进程异常退出：%v", err)
	}
	reacquired, err := Acquire(stateDir, "dev-1", dirA)
	if err != nil {
		t.Fatalf("持有锁的进程退出后应自动释放，重新加锁失败：%v", err)
	}
	_ = reacquired.Unlock()
}

// 验证依靠 OS 内核真实文件句柄/fd 锁（而非"锁文件存在"标记）：子进程被 Kill 强杀未调用 Unlock 时，锁依然立即自动释放。
func TestProcessKillAutomaticallyReleasesOSDirectoryLock(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	target := filepath.Join(root, "crash-dir")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(os.Args[0], "-test.run=TestHelperHoldDirLock")
	cmd.Env = append(os.Environ(),
		"LABEX_DIRLOCK_HELPER=1",
		"LABEX_DIRLOCK_STATE="+stateDir,
		"LABEX_DIRLOCK_DEVICE=dev-kill",
		"LABEX_DIRLOCK_TARGET="+target,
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
		t.Fatalf("启动子进程失败：%v", err)
	}
	defer func() {
		_ = stdin.Close()
	}()

	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || !strings.Contains(line, "LOCKED") {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("子进程未能持锁：%q, err=%v", line, err)
	}

	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("Kill 子进程失败：%v", err)
	}
	_ = cmd.Wait()

	// 注意此时 stateDir/locks/*.lock 磁盘文件依然存在，但内核句柄随进程终止关闭，重新加锁必须立即可得！
	lockAfterKill, err := Acquire(stateDir, "dev-kill", target)
	if err != nil {
		t.Fatalf("持锁进程崩溃退出后锁应自动释放（不得受残留锁文件阻塞），实际失败：%v", err)
	}
	_ = lockAfterKill.Unlock()
}
