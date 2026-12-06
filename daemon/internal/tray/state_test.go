package tray

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
)

func TestStateHubProjectsAuthoritativeSourcesAndNeverExposesTokens(t *testing.T) {
	cursor := int64(12)
	hub := NewStateHub(AuthoritativeSources{
		DaemonVersion: "v1.2.3-test",
		StateDir:      `C:\Users\alice\AppData\Local\LabexAgent`,
		ConfigPath:    `C:\Users\alice\AppData\Local\LabexAgent\config.json`,
		TraySupported: true,
		ReadIdentity: func() IdentitySnapshot {
			return IdentitySnapshot{
				Paired:             true,
				DeviceID:           "dev-100",
				DeviceName:         "DEV-HOST",
				ServerURL:          "https://labex.example.com",
				CredentialLocation: "Windows 凭据管理器 (LabexAgent:device-credentials)",
			}
		},
		ReadBindings: func() ([]BindingStatus, error) {
			return []BindingStatus{{ProjectID: 42, LocalPath: `D:\work\proj`, Cursor: cursor}}, nil
		},
	})

	hub.RefreshFromSources()
	hub.SetConnectionState(device.StateConnected, "", 2, []string{"42", "99"})
	cursor = 15
	hub.RecordSyncTimings("42", 8, 20*time.Millisecond, 5*time.Millisecond, 30*time.Millisecond, 4*time.Millisecond, 60*time.Millisecond)

	snap := hub.Snapshot()
	if !snap.Paired || snap.DeviceID != "dev-100" || snap.ConnectionState != device.StateConnected {
		t.Fatalf("unexpected snapshot status: %+v", snap)
	}
	if snap.ConnectionLabel != "在线 · 已连接" {
		t.Fatalf("ConnectionLabel = %q, want 在线 · 已连接", snap.ConnectionLabel)
	}
	if snap.PendingCount != 2 || len(snap.PendingWorkspaces) != 2 {
		t.Fatalf("pending workspaces mismatch: %d %v", snap.PendingCount, snap.PendingWorkspaces)
	}
	if len(snap.Bindings) != 1 || snap.Bindings[0].Cursor != 15 {
		t.Fatalf("expected refreshed binding cursor=15, got %+v", snap.Bindings)
	}
	if len(snap.RecentSyncs) != 1 || snap.RecentSyncs[0].WorkspaceID != "42" || snap.RecentSyncs[0].Files != 8 {
		t.Fatalf("unexpected recent sync records: %+v", snap.RecentSyncs)
	}
	if snap.Capabilities["sync"] != true || snap.Capabilities["exec"] || snap.Capabilities["ruleset"] {
		t.Fatalf("capabilities must honestly mark sync=true and exec/ruleset=false, got %+v", snap.Capabilities)
	}
}

func TestStateHubCredentialUnavailableFailsVisibleAndDoesNotReportUnpaired(t *testing.T) {
	hub := NewStateHub(AuthoritativeSources{
		DaemonVersion: "v1.2.3-test",
		ReadIdentity: func() IdentitySnapshot {
			return IdentitySnapshot{
				Paired:          false,
				CredentialError: "Linux Secret Service is unavailable",
			}
		},
		ReadBindings: func() ([]BindingStatus, error) { return nil, nil },
	})

	hub.RefreshFromSources()
	snap := hub.Snapshot()
	if snap.Paired {
		t.Fatal("Paired must be false when credential store is unavailable")
	}
	if snap.ConnectionState != ConnectionStateError || snap.ConnectionLabel != "凭据库不可用" {
		t.Fatalf("must fail visible on credential error, got state=%q label=%q", snap.ConnectionState, snap.ConnectionLabel)
	}
	if !strings.Contains(snap.ConnectionDetail, "Secret Service") {
		t.Fatalf("ConnectionDetail = %q, want reason preserved", snap.ConnectionDetail)
	}
}

func TestStateHubCapsRecentSyncHistoryAndRecordsFailures(t *testing.T) {
	hub := NewStateHub(AuthoritativeSources{
		ReadIdentity: func() IdentitySnapshot { return IdentitySnapshot{Paired: true, DeviceID: "d1"} },
		ReadBindings: func() ([]BindingStatus, error) { return nil, nil },
	})
	for i := 0; i < DefaultMaxRecentSyncRecords+5; i++ {
		hub.RecordSyncTimings("42", i+1, time.Millisecond, time.Millisecond, time.Millisecond, time.Millisecond, 5*time.Millisecond)
	}
	hub.RecordSyncFailure("42", errors.New("dir locked"))

	snap := hub.Snapshot()
	if len(snap.RecentSyncs) != DefaultMaxRecentSyncRecords {
		t.Fatalf("len(RecentSyncs) = %d, want capped at %d", len(snap.RecentSyncs), DefaultMaxRecentSyncRecords)
	}
	if snap.RecentSyncs[0].Error != "dir locked" {
		t.Fatalf("most recent record should be the failure first, got %+v", snap.RecentSyncs[0])
	}
}
