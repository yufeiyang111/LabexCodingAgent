package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsPerUserInstallerContract(t *testing.T) {
	issPath := filepath.Join("..", "..", "..", "deploy", "windows", "desktop", "LabexAgent.iss")
	raw, err := os.ReadFile(issPath)
	if err != nil {
		t.Fatalf("read %s: %v", issPath, err)
	}
	text := string(raw)

	for _, required := range []string{
		"PrivilegesRequired=lowest",
		`DefaultDirName={localappdata}\Programs\LabexAgent`,
		`Source: "labex-daemon.exe"; DestDir: "{app}"`,
		`Source: "labex-gui.exe"; DestDir: "{app}"`,
		`Source: "MicrosoftEdgeWebview2Setup.exe"; DestDir: "{app}"`,
		`Name: "{userdesktop}\LabexAgent.lnk"; Filename: "{app}\labex-gui.exe"`,
		`Name: "{userprograms}\LabexAgent\LabexAgent.lnk"; Filename: "{app}\labex-gui.exe"`,
	} {
		if !strings.Contains(text, required) {
			t.Fatalf("LabexAgent.iss missing required directive %q", required)
		}
	}

	for _, forbidden := range []string{
		"PrivilegesRequired=admin",
		"{commonpf}",
		"{pf}",
		"{localappdata}\\LabexAgent",
		"uninsdeleteall",
		"HKLM",
	} {
		if strings.Contains(strings.ToLower(text), strings.ToLower(forbidden)) {
			t.Fatalf("LabexAgent.iss must not contain forbidden system-wide/user-data pattern %q", forbidden)
		}
	}
}
