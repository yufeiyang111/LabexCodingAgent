package tray

import (
	"crypto/sha256"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(start time.Time) *fakeClock {
	return &fakeClock{now: start}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func TestUISessionManagerUsesDigestKeysAndAtomicSingleUseBootstrap(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 8, 13, 0, 0, 0, time.UTC))
	mgr := NewUISessionManager(UISessionConfig{
		BootstrapTTL: 30 * time.Second,
		SessionTTL:   2 * time.Hour,
		Now:          clock.Now,
	})

	if _, err := mgr.IssueBootstrap("", SessionCapability("exec")); err == nil {
		t.Fatal("must reject unsupported capability exec")
	}
	if _, err := mgr.IssueBootstrap(""); err == nil {
		t.Fatal("must reject empty capabilities")
	}

	grant, err := mgr.IssueBootstrap("", CapabilitySync, CapabilityShutdown)
	if err != nil {
		t.Fatalf("IssueBootstrap: %v", err)
	}
	if grant.BootstrapToken == "" || grant.HostID == "" {
		t.Fatalf("expected non-empty token and hostID, got %+v", grant)
	}

	// 验证内存 map 只以 SHA-256 摘要作为查找键。
	wantBootstrapDigest := sha256.Sum256([]byte(grant.BootstrapToken))
	mgr.mu.Lock()
	if _, ok := mgr.bootstraps[wantBootstrapDigest]; !ok {
		mgr.mu.Unlock()
		t.Fatal("bootstrap map must key entries by sha256 digest")
	}
	mgr.mu.Unlock()

	// 并发 16 次兑换同一 bootstrap，只允许成功一次。
	const contenders = 16
	var wg sync.WaitGroup
	var wins atomic.Int32
	var wonSecret string
	var secretMu sync.Mutex
	for i := 0; i < contenders; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			secret, info, exErr := mgr.ExchangeBootstrap(grant.BootstrapToken)
			if exErr == nil {
				wins.Add(1)
				secretMu.Lock()
				wonSecret = secret
				secretMu.Unlock()
				if info.HostID != grant.HostID || len(info.Capabilities) != 2 {
					t.Errorf("unexpected SessionInfo: %+v", info)
				}
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 || wonSecret == "" || wonSecret == grant.BootstrapToken {
		t.Fatalf("expected exactly 1 bootstrap winner with distinct secret, wins=%d", wins.Load())
	}

	// bootstrap 已被删除，session 键同样使用摘要。
	wantSessionDigest := sha256.Sum256([]byte(wonSecret))
	mgr.mu.Lock()
	if len(mgr.bootstraps) != 0 {
		mgr.mu.Unlock()
		t.Fatalf("consumed bootstrap must be removed immediately, remaining=%d", len(mgr.bootstraps))
	}
	if _, ok := mgr.sessions[wantSessionDigest]; !ok {
		mgr.mu.Unlock()
		t.Fatal("session map must key entries by sha256 digest")
	}
	mgr.mu.Unlock()

	if _, err := mgr.Authorize(wonSecret, CapabilitySync); err != nil {
		t.Fatalf("Authorize sync: %v", err)
	}
	if _, err := mgr.Authorize(wonSecret, CapabilityShutdown); err != nil {
		t.Fatalf("Authorize shutdown: %v", err)
	}

	// 推进时钟使 session 过期。
	clock.Advance(2*time.Hour + time.Second)
	if _, err := mgr.Authorize(wonSecret, CapabilitySync); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("expired session got %v, want ErrSessionExpired", err)
	}
}

func TestUISessionManagerBootstrapExpiryHostIsolationAndCapabilities(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 8, 13, 0, 0, 0, time.UTC))
	mgr := NewUISessionManager(UISessionConfig{
		BootstrapTTL: 10 * time.Second,
		SessionTTL:   time.Hour,
		Now:          clock.Now,
	})

	// 1. 过期 bootstrap 不能兑换且被清除。
	expiredGrant, err := mgr.IssueBootstrap("host-exp", CapabilitySync)
	if err != nil {
		t.Fatalf("IssueBootstrap(exp): %v", err)
	}
	clock.Advance(10 * time.Second)
	if _, _, err := mgr.ExchangeBootstrap(expiredGrant.BootstrapToken); !errors.Is(err, ErrBootstrapExpired) {
		t.Fatalf("expired bootstrap got %v, want ErrBootstrapExpired", err)
	}
	if _, _, err := mgr.ExchangeBootstrap(expiredGrant.BootstrapToken); !errors.Is(err, ErrInvalidBootstrap) {
		t.Fatalf("reusing expired bootstrap got %v, want ErrInvalidBootstrap", err)
	}

	// 2. Host 1 与 Host 2 隔离：仅撤销 Host 1 时不影响 Host 2，且校验 capability subset。
	grant1, err := mgr.IssueBootstrap("host-1", CapabilitySync)
	if err != nil {
		t.Fatalf("IssueBootstrap(host-1): %v", err)
	}
	grant2, err := mgr.IssueBootstrap("host-2", CapabilitySync, CapabilityShutdown)
	if err != nil {
		t.Fatalf("IssueBootstrap(host-2): %v", err)
	}
	secret1, _, err := mgr.ExchangeBootstrap(grant1.BootstrapToken)
	if err != nil {
		t.Fatalf("ExchangeBootstrap(host-1): %v", err)
	}
	secret2, _, err := mgr.ExchangeBootstrap(grant2.BootstrapToken)
	if err != nil {
		t.Fatalf("ExchangeBootstrap(host-2): %v", err)
	}

	if _, err := mgr.Authorize(secret1, CapabilityShutdown); !errors.Is(err, ErrInsufficientCapability) {
		t.Fatalf("sync-only session requesting shutdown got %v, want ErrInsufficientCapability", err)
	}

	// Host 1 未兑换的第二个 bootstrap 随 RevokeHost 一起失效。
	pending1, err := mgr.IssueBootstrap("host-1", CapabilitySync)
	if err != nil {
		t.Fatalf("IssueBootstrap(pending host-1): %v", err)
	}
	grant1.Revoke()

	if _, err := mgr.Authorize(secret1, CapabilitySync); !errors.Is(err, ErrSessionUnauthorized) {
		t.Fatalf("revoked host-1 session got %v, want ErrSessionUnauthorized", err)
	}
	if _, _, err := mgr.ExchangeBootstrap(pending1.BootstrapToken); !errors.Is(err, ErrInvalidBootstrap) {
		t.Fatalf("revoked host-1 pending bootstrap got %v, want ErrInvalidBootstrap", err)
	}
	if _, err := mgr.Authorize(secret2, CapabilityShutdown); err != nil {
		t.Fatalf("revoking host-1 must not affect host-2, got %v", err)
	}

	// Close 撤销全部并拒绝继续颁发。
	mgr.Close()
	if _, err := mgr.Authorize(secret2, CapabilitySync); !errors.Is(err, ErrSessionRevoked) {
		t.Fatalf("after Close session got %v, want ErrSessionRevoked", err)
	}
	if _, err := mgr.IssueBootstrap("host-3", CapabilitySync); !errors.Is(err, ErrSessionRevoked) {
		t.Fatalf("after Close IssueBootstrap got %v, want ErrSessionRevoked", err)
	}
}

func assertSessionCookieStrictAttributes(t *testing.T, cookie *http.Cookie) {
	t.Helper()
	if cookie == nil || cookie.Name != SessionCookieName || cookie.Value == "" {
		t.Fatalf("missing valid %s cookie: %+v", SessionCookieName, cookie)
	}
	if !cookie.HttpOnly {
		t.Fatal("session cookie must be HttpOnly")
	}
	if cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("session cookie SameSite = %v, want Strict", cookie.SameSite)
	}
	if cookie.Path != "/api" {
		t.Fatalf("session cookie Path = %q, want /api", cookie.Path)
	}
	if cookie.Domain != "" {
		t.Fatalf("session cookie Domain must be empty, got %q", cookie.Domain)
	}
	if cookie.Secure {
		t.Fatal("session cookie Secure must be false on HTTP loopback")
	}
	if cookie.MaxAge != 0 || !cookie.Expires.IsZero() {
		t.Fatalf("session cookie must be non-persistent, got MaxAge=%d Expires=%v", cookie.MaxAge, cookie.Expires)
	}
}
