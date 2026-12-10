package tray

import (
	"context"
	"testing"
)

func TestControllerOpenDashboardUsesInjectedOwnerCallback(t *testing.T) {
	hub := NewStateHub(AuthoritativeSources{ReadIdentity: func() IdentitySnapshot { return IdentitySnapshot{} }, ReadBindings: func() ([]BindingStatus, error) { return nil, nil }})
	called := 0
	ctrl := NewController(ControllerConfig{Hub: hub, Launcher: &spyLauncher{}, OpenDashboard: func() error { called++; return nil }})
	if err := ctrl.HandleMenuAction(MenuItem{Action: ActionOpenDashboard, Enabled: true}); err != nil {
		t.Fatalf("OpenDashboard callback: %v", err)
	}
	if called != 1 {
		t.Fatalf("OpenDashboard callback calls = %d, want 1", called)
	}
}

func TestControllerOpenDashboardPropagatesOwnerCallbackError(t *testing.T) {
	hub := NewStateHub(AuthoritativeSources{ReadIdentity: func() IdentitySnapshot { return IdentitySnapshot{} }, ReadBindings: func() ([]BindingStatus, error) { return nil, nil }})
	wantErr := context.Canceled
	ctrl := NewController(ControllerConfig{Hub: hub, Launcher: &spyLauncher{}, OpenDashboard: func() error { return wantErr }})
	if err := ctrl.HandleMenuAction(MenuItem{Action: ActionOpenDashboard, Enabled: true}); err != wantErr {
		t.Fatalf("OpenDashboard error = %v, want %v", err, wantErr)
	}
}
