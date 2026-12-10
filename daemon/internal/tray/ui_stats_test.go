package tray

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func startStatsUIServer(t *testing.T, hub *StateHub, opts UIServerOptions) *UIServer {
	t.Helper()
	srv, err := StartUIServerWithOptions(hub, opts)
	if err != nil {
		t.Fatalf("StartUIServerWithOptions: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})
	return srv
}

func unpairedHub() *StateHub {
	hub := NewStateHub(AuthoritativeSources{
		DaemonVersion: "v-test",
		StateDir:      `C:\Users\alice\AppData\Local\LabexAgent`,
		ReadIdentity: func() IdentitySnapshot {
			return IdentitySnapshot{Paired: false, PairedKnown: true}
		},
		ReadBindings: func() ([]BindingStatus, error) { return nil, nil },
	})
	hub.RefreshFromSources()
	return hub
}

func TestStatsEndpointIsAnonymousReadOnlyAndCarriesNoSecrets(t *testing.T) {
	store, err := OpenStatsStore(filepath.Join(t.TempDir(), StatsDBFileName))
	if err != nil {
		t.Fatalf("OpenStatsStore: %v", err)
	}
	defer func() { _ = store.Close() }()

	base := time.UnixMilli(1_700_000_000_000)
	if err := store.Record(okStatsRow(base, 2, 100*time.Millisecond)); err != nil {
		t.Fatalf("Record: %v", err)
	}
	if err := store.Record(StatsRow{StartedAt: base.Add(time.Minute), WorkspaceID: "42",
		Outcome: StatsOutcomeFailed, Total: time.Second, ErrorKind: "apply"}); err != nil {
		t.Fatalf("Record: %v", err)
	}

	// 未配对也必须能查：统计与配对无关。
	srv := startStatsUIServer(t, unpairedHub(), UIServerOptions{Stats: store})

	resp, err := http.Get(srv.URL() + "api/stats")
	if err != nil {
		t.Fatalf("GET /api/stats: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/api/stats status = %d, body=%s", resp.StatusCode, raw)
	}
	if resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("安全头缺失：%v", resp.Header)
	}

	var summary StatsSummary
	if err := json.Unmarshal(raw, &summary); err != nil {
		t.Fatalf("decode /api/stats: %v", err)
	}
	if summary.Total != 2 || summary.Succeeded != 1 || summary.Failed != 1 || summary.TotalFiles != 2 {
		t.Fatalf("聚合不对：%+v", summary)
	}
	if summary.AvgTotalMS != 100 {
		t.Fatalf("平均耗时只算成功同步，应为 100ms，实际 %d", summary.AvgTotalMS)
	}

	lower := strings.ToLower(string(raw))
	for _, forbidden := range []string{"refreshtoken", "sessionticket", "token", "stats.db", "appdata", "labexagent"} {
		if strings.Contains(lower, forbidden) {
			t.Fatalf("统计响应不得包含 %q：%s", forbidden, raw)
		}
	}

	// 只读：POST 必须 405。
	postResp, err := http.Post(srv.URL()+"api/stats", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatalf("POST /api/stats: %v", err)
	}
	postResp.Body.Close()
	if postResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST /api/stats status = %d, want 405", postResp.StatusCode)
	}
}

func TestStatsEndpointKeepsHostAndOriginChecks(t *testing.T) {
	store, err := OpenStatsStore(filepath.Join(t.TempDir(), StatsDBFileName))
	if err != nil {
		t.Fatalf("OpenStatsStore: %v", err)
	}
	defer func() { _ = store.Close() }()

	srv := startStatsUIServer(t, unpairedHub(), UIServerOptions{Stats: store})

	badHost, _ := http.NewRequest(http.MethodGet, srv.URL()+"api/stats", nil)
	badHost.Host = "evil.example.com"
	hostResp, err := http.DefaultClient.Do(badHost)
	if err != nil {
		t.Fatalf("Host 请求：%v", err)
	}
	hostResp.Body.Close()
	if hostResp.StatusCode != http.StatusForbidden {
		t.Fatalf("非法 Host status = %d, want 403", hostResp.StatusCode)
	}

	crossOrigin, _ := http.NewRequest(http.MethodGet, srv.URL()+"api/stats", nil)
	crossOrigin.Header.Set("Origin", "https://evil.example.com")
	originResp, err := http.DefaultClient.Do(crossOrigin)
	if err != nil {
		t.Fatalf("Origin 请求：%v", err)
	}
	originResp.Body.Close()
	if originResp.StatusCode != http.StatusForbidden {
		t.Fatalf("跨源 Origin status = %d, want 403", originResp.StatusCode)
	}
}

func TestStatsEndpointReportsUnavailableWhenStoreMissing(t *testing.T) {
	srv := startStatsUIServer(t, unpairedHub(), UIServerOptions{})

	resp, err := http.Get(srv.URL() + "api/stats")
	if err != nil {
		t.Fatalf("GET /api/stats: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("统计库缺失时 status = %d, want 503（body=%s）", resp.StatusCode, raw)
	}
	var body apiErrorBody
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("decode error body: %v", err)
	}
	if body.Code != "stats_unavailable" || body.Message == "" {
		t.Fatalf("统计不可用必须带稳定错误码与说明：%+v", body)
	}
}
