package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/dirlock"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

func TestDesktopServiceWithUIHostFactoryOpensActivatesAndRoutesTrayActions(t *testing.T) {
	wss := newControllableSyncWSS(t)
	factory := &fakeUIHostProcessFactory{}
	trayHost := &cliTestTrayHost{ready: make(chan trayHostHandle, 1)}

	h := startServiceHarness(t, desktopServiceOptions{
		uiHostFactory: factory,
		trayHost:      trayHost,
	})
	h.waitState(t, tray.ConnectionStateUnpaired)
	workDir := newTestWorkspace(t)
	writeTestConfig(t, h.stateDir, []device.Binding{{ProjectID: 42, LocalPath: workDir}})
	saveTestCredentials(t, h.store, wss.srv.URL)
	h.waitStatus(t, device.StateConnected, true)

	var handle trayHostHandle
	select {
	case handle = <-trayHost.ready:
	case <-time.After(10 * time.Second):
		t.Fatal("desktop-service tray host did not start")
	}

	status := h.status(t)
	if !status.WindowHostAvailable {
		t.Fatalf("WindowHostAvailable = false when uiHostFactory injected: %+v", status)
	}

	// 1. IPC OpenWindow 启动唯一宿主；托盘 ActionOpenDashboard 复用并激活同一个宿主。
	if err := h.client.OpenWindow(context.Background()); err != nil {
		t.Fatalf("IPC OpenWindow: %v", err)
	}
	if factory.count() != 1 {
		t.Fatalf("hosts started = %d, want 1", factory.count())
	}
	host1 := factory.process(0)
	boot1 := <-host1.commands
	if boot1.Type != uiHostCommandBootstrap || boot1.URL == "" || boot1.Token == "" {
		t.Fatalf("unexpected bootstrap command: %#v", boot1)
	}

	if err := handle.ctrl.HandleMenuAction(tray.MenuItem{Action: tray.ActionOpenDashboard, Enabled: true}); err != nil {
		t.Fatalf("tray ActionOpenDashboard: %v", err)
	}
	if factory.count() != 1 {
		t.Fatalf("tray OpenDashboard started duplicate host: %d", factory.count())
	}
	act := <-host1.commands
	if act.Type != uiHostCommandActivate {
		t.Fatalf("tray OpenDashboard command = %q, want activate", act.Type)
	}

	// 2. 宿主进程关闭/崩溃后会话失效，但后台 service 与 WSS 连接持续运行，托盘可重开新宿主。
	_, cookie1 := uiExchangeCookie(t, boot1.URL, tray.HostSessionGrant{BootstrapToken: boot1.Token})
	host1.exit(errors.New("window closed"))

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		code, _ := postUIAction(t, boot1.URL+"api/sync", boot1.Origin, cookie1)
		if code == http.StatusUnauthorized {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if code, _ := postUIAction(t, boot1.URL+"api/sync", boot1.Origin, cookie1); code != http.StatusUnauthorized {
		t.Fatalf("session after host exit must be 401, got %d", code)
	}
	if got := h.status(t); got.ConnectionState != device.StateConnected {
		t.Fatalf("daemon must stay connected after UI window closed, got %+v", got)
	}

	if err := handle.ctrl.HandleMenuAction(tray.MenuItem{Action: tray.ActionOpenDashboard, Enabled: true}); err != nil {
		t.Fatalf("tray reopen OpenDashboard: %v", err)
	}
	if factory.count() != 2 {
		t.Fatalf("expected reopen host #2, got %d", factory.count())
	}
	host2 := factory.process(1)
	boot2 := <-host2.commands

	// 3. 托盘 ActionQuit 走同一有序退出路径，并关闭在途 host、撤销 session、释放锁。
	if err := handle.ctrl.HandleMenuAction(tray.MenuItem{Action: tray.ActionQuit, Enabled: true}); err != nil {
		t.Fatalf("tray ActionQuit: %v", err)
	}
	select {
	case runErr := <-h.done:
		h.exited = true
		if runErr != nil {
			t.Fatalf("desktop-service quit error: %v", runErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("desktop-service did not exit after tray Quit")
	}
	if !host2.stopped.Load() {
		t.Fatal("service shutdown must stop active UI host")
	}
	if _, _, err := h.service.sessions.ExchangeBootstrap(boot2.Token); !errors.Is(err, tray.ErrSessionRevoked) {
		t.Fatalf("expected revoked bootstrap after service quit, got %v", err)
	}
	waitForRuntimeLockReleased(t, h.stateDir)
}

func TestLegacyTrayRunnerWiresUISessionSyncOpenDashboardAndRevokesOnQuit(t *testing.T) {
	cfgRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)

	workDir := newTestWorkspace(t)
	wss := newControllableSyncWSS(t)
	wss.setAutoBatch(true)
	store, _ := useTestKeyringStore(t)
	saveTestCredentials(t, store, wss.srv.URL)

	host := &cliTestTrayHost{ready: make(chan trayHostHandle, 1)}
	prevTrayHost := openTrayHost
	openTrayHost = func(bool) tray.Host { return host }
	t.Cleanup(func() { openTrayHost = prevTrayHost })

	factory := &fakeUIHostProcessFactory{}
	prevFactory := newTrayUIHostFactory
	newTrayUIHostFactory = func() uiHostProcessFactory { return factory }
	t.Cleanup(func() { newTrayUIHostFactory = prevFactory })

	var wg sync.WaitGroup
	errCh := make(chan error, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		errCh <- runTrayWithContext(context.Background(), []string{"--bind", fmt.Sprintf("42=%s", workDir)})
	}()

	var handle trayHostHandle
	select {
	case handle = <-host.ready:
	case <-time.After(10 * time.Second):
		t.Fatal("legacy tray did not start")
	}

	// 等 WSS 连上。
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if handle.hub.Snapshot().ConnectionState == device.StateConnected {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if got := handle.hub.Snapshot().ConnectionState; got != device.StateConnected {
		t.Fatalf("tray did not connect: %q", got)
	}

	// 1. OpenDashboard 打开唯一 host，第二次复用，不另起 desktop-service。
	if err := handle.ctrl.HandleMenuAction(tray.MenuItem{Action: tray.ActionOpenDashboard, Enabled: true}); err != nil {
		t.Fatalf("OpenDashboard: %v", err)
	}
	if err := handle.ctrl.HandleMenuAction(tray.MenuItem{Action: tray.ActionOpenDashboard, Enabled: true}); err != nil {
		t.Fatalf("second OpenDashboard: %v", err)
	}
	if factory.count() != 1 {
		t.Fatalf("legacy tray started %d hosts, want 1", factory.count())
	}
	uiHost := factory.process(0)
	boot := <-uiHost.commands
	act := <-uiHost.commands
	if boot.Type != uiHostCommandBootstrap || act.Type != uiHostCommandActivate {
		t.Fatalf("unexpected commands: boot=%#v act=%#v", boot, act)
	}

	// 2. 通过 UI HTTP 接口兑换 session：有 sync 权限可同步；无 shutdown 权限返回 403。
	origin, cookie := uiExchangeCookie(t, boot.URL, tray.HostSessionGrant{BootstrapToken: boot.Token})
	stopCode, stopBody := postUIAction(t, boot.URL+"api/shutdown", origin, cookie)
	if stopCode != http.StatusForbidden || !strings.Contains(stopBody, "insufficient_capability") {
		t.Fatalf("legacy Windows tray UI session must not grant shutdown, got %d body=%s", stopCode, stopBody)
	}
	syncCode, syncBody := postUIAction(t, boot.URL+"api/sync", origin, cookie)
	if syncCode != http.StatusAccepted {
		t.Fatalf("legacy tray POST /api/sync got %d body=%s", syncCode, syncBody)
	}
	awaitSignal(t, wss.appliedSeen, "legacy tray UI /api/sync 必须触发真实同步并完成 sync.applied")

	// 3. 关窗退出仅使 UI session 失效，legacy tray 进程与目录锁仍保持运行。
	uiHost.exit(nil)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		code, _ := postUIAction(t, boot.URL+"api/sync", origin, cookie)
		if code == http.StatusUnauthorized {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if code, _ := postUIAction(t, boot.URL+"api/sync", origin, cookie); code != http.StatusUnauthorized {
		t.Fatalf("cookie after tray UI window closed must be 401, got %d", code)
	}
	if _, lockErr := dirlock.Acquire(device.DefaultStateDir(), "dev-service-1", workDir); !errors.Is(lockErr, dirlock.ErrDirectoryLocked) {
		t.Fatalf("directory lock must stay held after UI window closed, got %v", lockErr)
	}

	// 4. Tray Quit 走统一清理退出并释放目录锁与 runtime 锁。
	if err := handle.ctrl.HandleMenuAction(tray.MenuItem{Action: tray.ActionQuit, Enabled: true}); err != nil {
		t.Fatalf("ActionQuit: %v", err)
	}
	if runErr := <-errCh; runErr != nil {
		t.Fatalf("runTrayWithContext error on quit: %v", runErr)
	}
	wg.Wait()
	waitForRuntimeLockReleased(t, device.DefaultStateDir())
}
