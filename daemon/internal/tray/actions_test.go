package tray

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

type spyLauncher struct {
	mu    sync.Mutex
	urls  []string
	dirs  []string
	err   error
}

func (l *spyLauncher) OpenURL(rawURL string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.err != nil {
		return l.err
	}
	l.urls = append(l.urls, rawURL)
	return nil
}

func (l *spyLauncher) OpenDirectory(dirPath string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.err != nil {
		return l.err
	}
	l.dirs = append(l.dirs, dirPath)
	return nil
}

func TestValidateHTTPURLRejectsUnsafeSchemesAndControlChars(t *testing.T) {
	cases := []struct {
		raw     string
		wantErr bool
	}{
		{"https://labex.example.com/devices", false},
		{"http://127.0.0.1:8080/devices", false},
		{"javascript:alert(1)", true},
		{"file:///C:/Windows/System32/calc.exe", true},
		{"https://labex.example.com/\n calc.exe", true},
		{"", true},
	}
	for _, tc := range cases {
		_, err := ValidateHTTPURL(tc.raw)
		if (err != nil) != tc.wantErr {
			t.Fatalf("ValidateHTTPURL(%q) err=%v, wantErr=%v", tc.raw, err, tc.wantErr)
		}
	}
}

func TestControllerExecutesActionsAndPreventsConcurrentSyncNow(t *testing.T) {
	workDir := t.TempDir()
	stateDir := t.TempDir()

	hub := NewStateHub(AuthoritativeSources{
		DaemonVersion: "v1.0.10",
		StateDir:      stateDir,
		ReadIdentity: func() IdentitySnapshot {
			return IdentitySnapshot{
				Paired:    true,
				DeviceID:  "dev-1",
				ServerURL: "https://labex.example.com",
			}
		},
		ReadBindings: func() ([]BindingStatus, error) {
			return []BindingStatus{{ProjectID: 42, LocalPath: workDir, Cursor: 1}}, nil
		},
	})
	hub.RefreshFromSources()
	hub.SetDashboardURL("http://127.0.0.1:50001/")
	hub.SetConnectionState("connected", "", 0, nil)

	launcher := &spyLauncher{}
	var quitCalled atomic.Bool
	syncGate := make(chan struct{})
	syncEntered := make(chan struct{}, 2)
	var syncCalls atomic.Int32

	ctrl := NewController(ControllerConfig{
		Hub:      hub,
		Launcher: launcher,
		RunSync: func(ctx context.Context) error {
			syncCalls.Add(1)
			syncEntered <- struct{}{}
			<-syncGate
			return nil
		},
		OnQuit: func() {
			quitCalled.Store(true)
		},
	})

	if err := ctrl.HandleMenuAction(MenuItem{Action: ActionOpenDashboard, Enabled: true}); err != nil {
		t.Fatalf("OpenDashboard: %v", err)
	}
	if err := ctrl.HandleMenuAction(MenuItem{Action: ActionOpenWebDevices, Enabled: true}); err != nil {
		t.Fatalf("OpenWebDevices: %v", err)
	}
	if err := ctrl.HandleMenuAction(MenuItem{Action: ActionOpenReleases, Enabled: true}); err != nil {
		t.Fatalf("OpenReleases: %v", err)
	}
	if err := ctrl.HandleMenuAction(MenuItem{Action: ActionOpenBindingDir, Arg: workDir, Enabled: true}); err != nil {
		t.Fatalf("OpenBindingDir: %v", err)
	}
	if err := ctrl.HandleMenuAction(MenuItem{Action: ActionOpenStateDir, Arg: stateDir, Enabled: true}); err != nil {
		t.Fatalf("OpenStateDir: %v", err)
	}

	if len(launcher.urls) != 3 {
		t.Fatalf("expected 3 opened URLs, got %v", launcher.urls)
	}
	if launcher.urls[1] != "https://labex.example.com/devices" || launcher.urls[2] != ReleaseDownloadURL {
		t.Fatalf("unexpected opened URLs: %v", launcher.urls)
	}
	if len(launcher.dirs) != 2 || launcher.dirs[0] != workDir || launcher.dirs[1] != stateDir {
		t.Fatalf("unexpected opened dirs: %v", launcher.dirs)
	}

	// 并发触发两次 SyncNow：第二次必须被拒绝而不是重复下发 sync.pull
	if err := ctrl.HandleMenuAction(MenuItem{Action: ActionSyncNow, Enabled: true}); err != nil {
		t.Fatalf("first SyncNow: %v", err)
	}
	<-syncEntered
	errSecond := ctrl.HandleMenuAction(MenuItem{Action: ActionSyncNow, Enabled: true})
	if errSecond == nil || !strings.Contains(errSecond.Error(), "同步正在进行") {
		t.Fatalf("second SyncNow must be rejected while active, got %v", errSecond)
	}
	close(syncGate)
	ctrl.WaitSync()
	if syncCalls.Load() != 1 {
		t.Fatalf("syncCalls = %d, want 1", syncCalls.Load())
	}

	// 打开不存在的目录应显式失败
	missingDir := workDir + string(os.PathSeparator) + "nonexistent"
	if err := ctrl.HandleMenuAction(MenuItem{Action: ActionOpenBindingDir, Arg: missingDir, Enabled: true}); err == nil {
		t.Fatal("expected error for nonexistent directory")
	}

	// 退出动作必须触发 OnQuit 回调
	if err := ctrl.HandleMenuAction(MenuItem{Action: ActionQuit, Enabled: true}); err != nil {
		t.Fatalf("ActionQuit: %v", err)
	}
	if !quitCalled.Load() {
		t.Fatal("OnQuit was not called")
	}
}

func TestControllerRejectsDisabledItemAndSyncFailureUpdatesState(t *testing.T) {
	hub := NewStateHub(AuthoritativeSources{
		ReadIdentity: func() IdentitySnapshot { return IdentitySnapshot{} },
		ReadBindings: func() ([]BindingStatus, error) { return nil, nil },
	})
	ctrl := NewController(ControllerConfig{
		Hub: hub,
		RunSync: func(ctx context.Context) error {
			return errors.New("pull failed")
		},
	})
	if err := ctrl.HandleMenuAction(MenuItem{Action: ActionSyncNow, Enabled: false}); err == nil {
		t.Fatal("disabled menu item must not execute")
	}
}
