package desktop

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"strings"
	"testing"
)

func TestHostFrameRoundTripAndSizeLimits(t *testing.T) {
	var buf bytes.Buffer
	want := HostMessage{
		Type:   HostCommandBootstrap,
		Origin: "http://127.0.0.1:43127",
		URL:    "http://127.0.0.1:43127/",
		Token:  "boot-secret-token",
	}
	if err := WriteHostFrame(&buf, want); err != nil {
		t.Fatalf("WriteHostFrame: %v", err)
	}
	got, err := ReadHostFrame(&buf)
	if err != nil {
		t.Fatalf("ReadHostFrame: %v", err)
	}
	if got != want {
		t.Fatalf("HostMessage = %#v, want %#v", got, want)
	}

	if err := WriteHostFrame(&buf, HostMessage{Type: HostCommandBootstrap, Token: strings.Repeat("x", MaxHostFrameBytes+1)}); err == nil {
		t.Fatal("WriteHostFrame must reject oversized frame")
	}

	for _, badLen := range []uint32{0, MaxHostFrameBytes + 1, 0x7fffffff} {
		var hdr [4]byte
		binary.BigEndian.PutUint32(hdr[:], badLen)
		if _, err := ReadHostFrame(bytes.NewReader(hdr[:])); err == nil {
			t.Fatalf("ReadHostFrame must reject length %d before reading payload", badLen)
		}
	}
}

func TestClassifyUINavigationAndNewWindowUserInitiated(t *testing.T) {
	const origin = "http://127.0.0.1:43127"

	if ClassifyUINavigation("about:blank", origin, true) != UINavigationAllow {
		t.Fatal("initial about:blank must be allowed")
	}
	if ClassifyUINavigation("about:blank", origin, false) != UINavigationCancel {
		t.Fatal("subsequent about:blank must be cancelled")
	}
	if ClassifyUINavigation("http://localhost:43127/", origin, false) != UINavigationCancel {
		t.Fatal("localhost alias must be cancelled")
	}
	if ClassifyUINavigation(origin+"/?token=leak", origin, false) != UINavigationCancel {
		t.Fatal("query string navigation must be cancelled")
	}
	if ClassifyUINewWindow("https://example.com/docs", origin, false) != UINewWindowCancel {
		t.Fatal("scripted external popup without user initiation must be cancelled")
	}
	if ClassifyUINewWindow(origin+"/devices", origin, false) != UINewWindowCancel {
		t.Fatal("scripted same-origin popup without user initiation must be cancelled")
	}
	if ClassifyUINewWindow("https://example.com/docs", origin, true) != UINewWindowExternal {
		t.Fatal("user-initiated https popup must open externally")
	}
	if ClassifyUINewWindow("file:///C:/Windows/System32/cmd.exe", origin, true) != UINewWindowCancel {
		t.Fatal("file scheme popup must be cancelled even when user initiated")
	}
}

func TestBuildBootstrapScriptGuardsExactOriginAndRejectsBadInputs(t *testing.T) {
	if _, err := BuildBootstrapScript("http://localhost:43127", "tok"); err == nil {
		t.Fatal("localhost origin must be rejected")
	}
	if _, err := BuildBootstrapScript("http://127.0.0.1:43127", "bad token"); err == nil {
		t.Fatal("token with whitespace must be rejected")
	}
	script, err := BuildBootstrapScript("http://127.0.0.1:43127", `tok-"quoted"`)
	if err != nil {
		t.Fatalf("BuildBootstrapScript: %v", err)
	}
	quotedToken, _ := json.Marshal(`tok-"quoted"`)
	for _, want := range []string{
		`window.location.origin !== expectedOrigin`,
		`window.__LABEX_UI_BOOTSTRAP__`,
		string(quotedToken),
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("script missing %q:\n%s", want, script)
		}
	}
}
