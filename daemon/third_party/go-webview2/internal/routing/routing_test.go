package routing

import "testing"

func TestOnceScriptRemovalRegistrationBeforeNavigation(t *testing.T) {
	var state OnceScriptRemoval
	if id, ready := state.Register("script-1"); ready || id != "" {
		t.Fatalf("registration alone should not remove script: id=%q ready=%v", id, ready)
	}
	if id, ready := state.NavigationCompleted(false); ready || id != "" {
		t.Fatalf("failed navigation should not remove script: id=%q ready=%v", id, ready)
	}
	id, ready := state.NavigationCompleted(true)
	if !ready || id != "script-1" {
		t.Fatalf("successful navigation should claim script removal: id=%q ready=%v", id, ready)
	}
	if id, ready := state.NavigationCompleted(true); ready || id != "" {
		t.Fatalf("pending removal should not be claimed twice: id=%q ready=%v", id, ready)
	}
	state.RemovalResult(true)
	if id, ready := state.NavigationCompleted(true); ready || id != "" {
		t.Fatalf("removed script should not be claimed again: id=%q ready=%v", id, ready)
	}
}

func TestOnceScriptRemovalNavigationBeforeRegistration(t *testing.T) {
	var state OnceScriptRemoval
	if id, ready := state.NavigationCompleted(true); ready || id != "" {
		t.Fatalf("navigation before registration should wait: id=%q ready=%v", id, ready)
	}
	id, ready := state.Register("script-2")
	if !ready || id != "script-2" {
		t.Fatalf("registration after navigation should claim removal: id=%q ready=%v", id, ready)
	}
	state.RemovalResult(false)
	id, ready = state.NavigationCompleted(true)
	if !ready || id != "script-2" {
		t.Fatalf("failed removal should be retryable: id=%q ready=%v", id, ready)
	}
}

func TestNavigationAllowed(t *testing.T) {
	const uri = "https://example.test/path"
	if !NavigationAllowed(uri, nil) {
		t.Fatal("missing callback should allow navigation")
	}
	called := false
	if NavigationAllowed(uri, func(got string) bool {
		called = true
		return got == uri
	}) != true || !called {
		t.Fatal("callback result or URI was not propagated")
	}
	if NavigationAllowed(uri, func(string) bool { return false }) {
		t.Fatal("false callback result should cancel navigation")
	}
	if NavigationAllowed(uri, func(string) bool { panic("callback failure") }) {
		t.Fatal("callback panic should cancel navigation")
	}
}

func TestNewWindowHandled(t *testing.T) {
	const uri = "https://example.test/popup"
	if NewWindowHandled(uri, true, nil) {
		t.Fatal("missing callback should leave request unhandled")
	}
	called := false
	gotInitiated := false
	if !NewWindowHandled(uri, true, func(got string, initiated bool) bool {
		called = true
		gotInitiated = initiated
		return got == uri
	}) || !called || !gotInitiated {
		t.Fatal("callback result, URI, or userInitiated was not propagated")
	}
	if NewWindowHandled(uri, false, func(_ string, initiated bool) bool { return initiated }) {
		t.Fatal("false callback result should leave request unhandled")
	}
	if !NewWindowHandled(uri, true, func(string, bool) bool { panic("callback failure") }) {
		t.Fatal("callback panic should fail closed (handled=true)")
	}
}
