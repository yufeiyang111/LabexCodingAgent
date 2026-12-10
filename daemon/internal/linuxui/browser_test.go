package linuxui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckGraphicalSession(t *testing.T) {
	err := CheckGraphicalSession(func(string) string { return "" })
	var pErr *PreflightError
	if !errors.As(err, &pErr) || pErr.Code != ErrCodeNoGraphicalSession {
		t.Fatalf("expected %q, got %v", ErrCodeNoGraphicalSession, err)
	}

	if err := CheckGraphicalSession(func(k string) string {
		if k == "DISPLAY" {
			return ":0"
		}
		return ""
	}); err != nil {
		t.Fatalf("DISPLAY should satisfy graphical session check: %v", err)
	}

	if err := CheckGraphicalSession(func(k string) string {
		if k == "WAYLAND_DISPLAY" {
			return "wayland-0"
		}
		return ""
	}); err != nil {
		t.Fatalf("WAYLAND_DISPLAY should satisfy graphical session check: %v", err)
	}
}

func TestDiscoverBrowserOrderOverrideAndMissingInstructions(t *testing.T) {
	found := map[string]string{
		"chromium":      "/usr/bin/chromium",
		"google-chrome": "/usr/bin/google-chrome",
	}
	cand, err := DiscoverBrowser(func(name string) (string, error) {
		if p, ok := found[name]; ok {
			return p, nil
		}
		return "", errors.New("not found")
	}, func(string) string { return "" })
	if err != nil {
		t.Fatalf("DiscoverBrowser: %v", err)
	}
	if cand.Path != "/usr/bin/google-chrome" {
		t.Fatalf("expected google-chrome priority, got %+v", cand)
	}

	// Custom override path must be validated without shell invocation.
	customExe := filepath.Join(t.TempDir(), "custom-chrome")
	if err := os.WriteFile(customExe, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	overrideCand, err := DiscoverBrowser(func(name string) (string, error) {
		return "", errors.New("not searched")
	}, func(k string) string {
		if k == "LABEX_LINUX_BROWSER" {
			return customExe
		}
		return ""
	})
	if err != nil || overrideCand.Path != customExe {
		t.Fatalf("override failed: cand=%+v err=%v", overrideCand, err)
	}

	// Missing browser must return actionable distro install steps and retry command.
	_, err = DiscoverBrowser(func(string) (string, error) {
		return "", errors.New("not found")
	}, func(string) string { return "" })
	var pErr *PreflightError
	if !errors.As(err, &pErr) || pErr.Code != ErrCodeBrowserMissing {
		t.Fatalf("expected %q, got %v", ErrCodeBrowserMissing, err)
	}
	for _, want := range []string{"apt", "dnf", "labex-daemon desktop", "chromium"} {
		if !strings.Contains(pErr.Message, want) {
			t.Fatalf("browser_missing message missing %q:\n%s", want, pErr.Message)
		}
	}
}

func TestCheckSharedLibrariesSkipsWrapperAndReportsMissingELFDeps(t *testing.T) {
	lddCalled := false
	err := CheckSharedLibraries("/usr/bin/chromium",
		func(string) bool { return false }, // shell wrapper, not ELF
		func(string) ([]byte, error) {
			lddCalled = true
			return nil, nil
		},
	)
	if err != nil || lddCalled {
		t.Fatalf("wrapper script must skip ldd check: err=%v called=%v", err, lddCalled)
	}

	err = CheckSharedLibraries("/usr/lib/chromium/chromium",
		func(string) bool { return true },
		func(string) ([]byte, error) {
			return []byte("\tlinux-vdso.so.1 (0x00007fff)\n\tlibgbm.so.1 => not found\n\tlibnss3.so => /lib/x86_64-linux-gnu/libnss3.so\n\tlibatk-1.0.so.0 => not found\n"), nil
		},
	)
	var pErr *PreflightError
	if !errors.As(err, &pErr) || pErr.Code != ErrCodeSharedLibraryMissing {
		t.Fatalf("expected %q, got %v", ErrCodeSharedLibraryMissing, err)
	}
	if !strings.Contains(pErr.Message, "libgbm.so.1") || !strings.Contains(pErr.Message, "libatk-1.0.so.0") {
		t.Fatalf("missing lib names not listed: %s", pErr.Message)
	}
}

func TestClassifyLaunchFailureAndBuildBrowserArgs(t *testing.T) {
	cases := []struct {
		name     string
		stderr   string
		wantCode string
	}{
		{
			name:     "shared library",
			stderr:   "/usr/lib/chromium/chromium: error while loading shared libraries: libnss3.so: cannot open shared object file: No such file or directory",
			wantCode: ErrCodeSharedLibraryMissing,
		},
		{
			name:     "missing display",
			stderr:   "[123:123:ERROR:ozone_platform_x11.cc(244)] Missing X server or $DISPLAY",
			wantCode: ErrCodeNoGraphicalSession,
		},
		{
			name:     "root user",
			stderr:   "Running as root without --no-sandbox is not supported. See https://crbug.com/638180.",
			wantCode: ErrCodeRootUnsupported,
		},
		{
			name:     "other failure",
			stderr:   "unexpected GPU crash",
			wantCode: ErrCodeBrowserLaunchFailed,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pErr := ClassifyLaunchFailure(errors.New("exit status 1"), tc.stderr)
			if pErr == nil || pErr.Code != tc.wantCode {
				t.Fatalf("got %#v, want code %q", pErr, tc.wantCode)
			}
		})
	}

	args := BuildBrowserArgs("/tmp/labex-ui-profile-123")
	joined := strings.Join(args, " ")
	for _, want := range []string{"--app=about:blank", "--user-data-dir=/tmp/labex-ui-profile-123", "--remote-debugging-port=0"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args missing %q: %v", want, args)
		}
	}
	if strings.Contains(joined, "--no-sandbox") {
		t.Fatalf("browser args must never contain --no-sandbox: %v", args)
	}
}
