package main

import (
	"testing"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"
)

func TestClassifyUIHostNavigationOnlyAllowsExactUIOrigin(t *testing.T) {
	origin := "http://127.0.0.1:43127"
	cases := []struct {
		name    string
		uri     string
		initial bool
		want    desktop.UINavigationAction
	}{
		{name: "same origin root", uri: origin + "/", want: desktop.UINavigationAllow},
		{name: "same origin api", uri: origin + "/api/status", want: desktop.UINavigationAllow},
		{name: "initial blank", uri: "about:blank", initial: true, want: desktop.UINavigationAllow},
		{name: "later blank", uri: "about:blank", want: desktop.UINavigationCancel},
		{name: "localhost alias", uri: "http://localhost:43127/", want: desktop.UINavigationCancel},
		{name: "wrong port", uri: "http://127.0.0.1:43128/", want: desktop.UINavigationCancel},
		{name: "external https", uri: "https://example.com/", want: desktop.UINavigationCancel},
		{name: "user info", uri: "http://user@127.0.0.1:43127/", want: desktop.UINavigationCancel},
		{name: "custom scheme", uri: "ms-settings:privacy", want: desktop.UINavigationCancel},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyUIHostNavigation(tc.uri, origin, tc.initial); got != tc.want {
				t.Fatalf("classifyUIHostNavigation(%q) = %v, want %v", tc.uri, got, tc.want)
			}
		})
	}
}

func TestClassifyUIHostNewWindowRoutesOnlySafeHTTPURLsExternally(t *testing.T) {
	origin := "http://127.0.0.1:43127"
	cases := []struct {
		name          string
		uri           string
		userInitiated bool
		want          desktop.UINewWindowAction
	}{
		{name: "same origin user", uri: origin + "/devices", userInitiated: true, want: desktop.UINewWindowCurrent},
		{name: "same origin scripted", uri: origin + "/devices", userInitiated: false, want: desktop.UINewWindowCancel},
		{name: "external https user", uri: "https://example.com/path", userInitiated: true, want: desktop.UINewWindowExternal},
		{name: "external https scripted", uri: "https://example.com/path", userInitiated: false, want: desktop.UINewWindowCancel},
		{name: "external http user", uri: "http://example.com/path", userInitiated: true, want: desktop.UINewWindowExternal},
		{name: "custom scheme", uri: "file:///C:/secret", userInitiated: true, want: desktop.UINewWindowCancel},
		{name: "no host", uri: "https:opaque", userInitiated: true, want: desktop.UINewWindowCancel},
		{name: "userinfo", uri: "https://user@example.com/", userInitiated: true, want: desktop.UINewWindowCancel},
		{name: "invalid URL", uri: "https://example.com/%zz", userInitiated: true, want: desktop.UINewWindowCancel},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyUIHostNewWindow(tc.uri, origin, tc.userInitiated); got != tc.want {
				t.Fatalf("classifyUIHostNewWindow(%q, user=%v) = %v, want %v", tc.uri, tc.userInitiated, got, tc.want)
			}
		})
	}
}
