package tray

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

type fakeHost struct {
	started     chan string
	onAction    func(ctrl *Controller)
	waitShutdown bool
}

func (h *fakeHost) Run(ctx context.Context, hub *StateHub, ctrl *Controller) error {
	if h.started != nil {
		h.started <- hub.Snapshot().DashboardURL
	}
	if h.onAction != nil {
		h.onAction(ctrl)
	}
	<-ctx.Done()
	return nil
}

func TestRunnerLifecycleStartsUIUpdatesDashboardURLAndStopsCleanly(t *testing.T) {
	hub := NewStateHub(AuthoritativeSources{
		DaemonVersion: "v1.0.10",
		TraySupported: true,
		ReadIdentity: func() IdentitySnapshot {
			return IdentitySnapshot{Paired: true, DeviceID: "dev-run-1", ServerURL: "https://labex.example.com"}
		},
		ReadBindings: func() ([]BindingStatus, error) { return nil, nil },
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var syncTriggered atomic.Bool
	ctrl := NewController(ControllerConfig{
		Hub: hub,
		RunSync: func(context.Context) error {
			syncTriggered.Store(true)
			return nil
		},
		OnQuit: cancel,
	})

	started := make(chan string, 1)
	host := &fakeHost{
		started: started,
		onAction: func(c *Controller) {
			_ = c.HandleMenuAction(MenuItem{Action: ActionQuit, Enabled: true})
		},
	}
	runner := &Runner{Host: host}
	done := make(chan error, 1)
	go func() {
		done <- runner.Run(ctx, hub, ctrl)
	}()

	var dashboardURL string
	select {
	case dashboardURL = <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("host did not receive DashboardURL in time")
	}
	if dashboardURL == "" {
		t.Fatal("DashboardURL must be populated before host.Run")
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Runner.Run returned error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Runner.Run did not exit after ActionQuit")
	}

	// 退出后本地 HTTP 服务器必须关闭，不再监听
	if _, err := http.Get(dashboardURL + "api/status"); err == nil {
		t.Fatal("UI server should be closed after Runner exits")
	}
}
