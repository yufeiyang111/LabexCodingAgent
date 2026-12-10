package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/dirlock"
)

// TestHelperHoldRuntimeLock 在子进程里持有 daemon-wide runtime 锁，配合验证
// 真实跨进程互斥。
//
// 必须阻塞在 stdin 管道上而不是裸 channel：子进程里所有 goroutine 都睡在一个
// 永远不会被关闭的 channel 上会触发 Go 运行时的死锁检测并 panic 退出，
// 锁随之被 OS 释放，测试就再也测不到互斥。
func TestHelperHoldRuntimeLock(t *testing.T) {
	if os.Getenv("LABEX_CLI_RUNTIME_HELPER") != "1" {
		return
	}
	stateDir := os.Getenv("LABEX_CLI_RUNTIME_STATE")
	lock, err := dirlock.AcquireRuntime(stateDir)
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

func startRuntimeLockHolder(t *testing.T, stateDir string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperHoldRuntimeLock$")
	cmd.Env = append(os.Environ(),
		"LABEX_CLI_RUNTIME_HELPER=1",
		"LABEX_CLI_RUNTIME_STATE="+stateDir,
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
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	reader := bufio.NewReader(stdout)
	line, err := reader.ReadString('\n')
	if err != nil || !strings.Contains(line, "LOCKED") {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("子进程未成功持有 runtime 锁：%q, err=%v", line, err)
	}
	return cmd
}

// TestRunDaemonRefusesToStartWhenRuntimeLockHeld 验证常驻 runtime 入口在另一个
// daemon 已持有 runtime 锁时明确报错，不建立第二条连接。
func TestRunDaemonRefusesToStartWhenRuntimeLockHeld(t *testing.T) {
	cfgRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)

	store, _ := useTestKeyringStore(t)
	if err := store.Save(device.Credentials{
		DeviceID:     "dev-runtime-1",
		RefreshToken: "tok-runtime",
		ServerURL:    "http://127.0.0.1:1",
		DeviceName:   "RUNTIME-PC",
	}); err != nil {
		t.Fatal(err)
	}

	stateDir, err := daemonStateDir("")
	if err != nil {
		t.Fatal(err)
	}
	startRuntimeLockHolder(t, stateDir)

	if _, probeErr := dirlock.AcquireRuntime(stateDir); !errors.Is(probeErr, dirlock.ErrRuntimeLocked) {
		t.Fatalf("前置条件：子进程必须真实持有 runtime 锁，实际：%v", probeErr)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err = runDaemonWithContext(ctx, nil)
	if !errors.Is(err, dirlock.ErrRuntimeLocked) {
		t.Fatalf("已有 daemon 持有 runtime 锁时必须返回 ErrRuntimeLocked，实际：%v", err)
	}
	if !strings.Contains(err.Error(), "已有另一个 daemon") {
		t.Fatalf("错误必须可读地说明已有 daemon 在运行，实际：%v", err)
	}
}

// TestRunTrayRefusesToStartWhenRuntimeLockHeld 验证 tray 与 run 共用同一把锁。
func TestRunTrayRefusesToStartWhenRuntimeLockHeld(t *testing.T) {
	cfgRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)

	store, _ := useTestKeyringStore(t)
	if err := store.Save(device.Credentials{
		DeviceID:     "dev-runtime-tray",
		RefreshToken: "tok-runtime-tray",
		ServerURL:    "http://127.0.0.1:1",
	}); err != nil {
		t.Fatal(err)
	}
	stateDir, err := daemonStateDir("")
	if err != nil {
		t.Fatal(err)
	}
	startRuntimeLockHolder(t, stateDir)

	if _, probeErr := dirlock.AcquireRuntime(stateDir); !errors.Is(probeErr, dirlock.ErrRuntimeLocked) {
		t.Fatalf("前置条件：子进程必须真实持有 runtime 锁，实际：%v", probeErr)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err = runTrayWithContext(ctx, nil)
	if !errors.Is(err, dirlock.ErrRuntimeLocked) {
		t.Fatalf("tray 与 run 必须共用 runtime 锁，实际：%v", err)
	}
}

// TestPairStatusUnpairDoNotTakeRuntimeLock 验证一次性命令不持有 runtime 锁。
func TestPairStatusUnpairDoNotTakeRuntimeLock(t *testing.T) {
	cfgRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)

	store, _ := useTestKeyringStore(t)
	if err := store.Save(device.Credentials{
		DeviceID:     "dev-runtime-once",
		RefreshToken: "tok-once",
		ServerURL:    "http://127.0.0.1:1",
	}); err != nil {
		t.Fatal(err)
	}
	stateDir, err := daemonStateDir("")
	if err != nil {
		t.Fatal(err)
	}

	// 子进程持有 runtime 锁期间，status / unpair 仍须正常工作。
	startRuntimeLockHolder(t, stateDir)

	if _, err := captureStdout(t, func() error { return runStatus(nil) }); err != nil {
		t.Fatalf("status 不得申请 runtime 锁：%v", err)
	}
	if err := runUnpair(nil); err != nil {
		t.Fatalf("unpair 不得申请 runtime 锁：%v", err)
	}
}
