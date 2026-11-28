//go:build !windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/dirlock"
)

// TestHelperRunDaemonForSignal 在子进程内执行真实 runDaemon（含 signal.NotifyContext），验证 SIGTERM / SIGINT 实机退出与解锁。
func TestHelperRunDaemonForSignal(t *testing.T) {
	if os.Getenv("LABEX_DAEMON_SIGNAL_HELPER") != "1" {
		return
	}
	bind := os.Getenv("LABEX_DAEMON_BIND")
	if err := runDaemon([]string{"--bind", bind}); err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
	os.Exit(0)
}

func TestRunDaemonUnixSignalsGracefulShutdownReleasesLock(t *testing.T) {
	if os.Getenv("LABEX_AGENT_TEST_SYSTEM_CREDENTIAL_STORE") != "1" {
		t.Skip("set LABEX_AGENT_TEST_SYSTEM_CREDENTIAL_STORE=1 inside an isolated unlocked Secret Service session")
	}
	signals := []syscall.Signal{syscall.SIGTERM, syscall.SIGINT}
	for _, sig := range signals {
		t.Run(sig.String(), func(t *testing.T) {
			cfgRoot := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", cfgRoot)
			workDir := filepath.Join(cfgRoot, "workspace")
			if err := os.MkdirAll(workDir, 0o755); err != nil {
				t.Fatal(err)
			}

			srv, pingSeen, wsClosed := newCliShutdownTestServer(t)
			deviceID := "dev-sig-" + strings.ToLower(sig.String())
			store := &device.CredentialStore{}
			if err := store.Save(device.Credentials{
				DeviceID:     deviceID,
				RefreshToken: "tok-sig",
				ServerURL:    srv.URL,
				DeviceName:   "LINUX-SIG",
			}); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := store.Clear(); err != nil {
					t.Errorf("clear temporary OS keyring entry: %v", err)
				}
			})
			stateDir := device.DefaultStateDir()
			if err := os.MkdirAll(stateDir, 0o700); err != nil {
				t.Fatal(err)
			}

			cmd := exec.Command(os.Args[0], "-test.run=TestHelperRunDaemonForSignal")
			cmd.Env = append(os.Environ(),
				"LABEX_DAEMON_SIGNAL_HELPER=1",
				"LABEX_DAEMON_BIND=42="+workDir,
				"XDG_CONFIG_HOME="+cfgRoot,
			)
			if err := cmd.Start(); err != nil {
				t.Fatalf("start signal daemon helper: %v", err)
			}
			t.Cleanup(func() {
				if cmd.Process != nil {
					_ = cmd.Process.Kill()
					_, _ = cmd.Process.Wait()
				}
			})

			select {
			case <-pingSeen:
			case <-time.After(3 * time.Second):
				t.Fatal("child daemon never reached connected heartbeat state")
			}

			// 跨进程确认子进程真实持有 OS flock。
			if _, lockErr := dirlock.Acquire(stateDir, deviceID, workDir); lockErr == nil {
				t.Fatal("expected parent process flock acquisition to fail while child daemon holds lock")
			}

			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatalf("send %s: %v", sig, err)
			}

			waitCh := make(chan error, 1)
			go func() {
				waitCh <- cmd.Wait()
			}()

			select {
			case waitErr := <-waitCh:
				if waitErr != nil {
					t.Fatalf("daemon exited with non-zero status on %s: %v", sig, waitErr)
				}
			case <-time.After(3 * time.Second):
				t.Fatalf("daemon ignored %s while connected", sig)
			}

			select {
			case <-wsClosed:
			case <-time.After(2 * time.Second):
				t.Fatal("server did not observe websocket close after signal shutdown")
			}

			reacquired, err := dirlock.Acquire(stateDir, deviceID, workDir)
			if err != nil {
				t.Fatalf("directory lock still held after %s exit: %v", sig, err)
			}
			_ = reacquired.Unlock()
		})
	}
}
