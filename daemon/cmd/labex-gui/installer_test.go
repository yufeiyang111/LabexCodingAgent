package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestWindowsPerUserInstallerContract 校验安装器脚本的静态契约。
//
// 这里的断言针对 .iss 文本，不是真实安装行为；真实装卸由 CI 的 windows-latest
// smoke 覆盖，本机手工验收另记于 deploy/windows/desktop/README.md。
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
		// 快捷方式名不带 .lnk：Setup 自己会追加扩展名，写了就变成 .lnk.lnk。
		`Name: "{userdesktop}\LabexAgent"; Filename: "{app}\labex-gui.exe"`,
		`Name: "{userprograms}\LabexAgent\LabexAgent"; Filename: "{app}\labex-gui.exe"`,
	} {
		if !strings.Contains(text, required) {
			t.Fatalf("LabexAgent.iss missing required directive %q", required)
		}
	}

	for _, forbidden := range []string{
		"PrivilegesRequired=admin",
		"{commonpf}",
		`{pf}`,
		"uninsdeleteall",
		"HKLM",
	} {
		if strings.Contains(strings.ToLower(text), strings.ToLower(forbidden)) {
			t.Fatalf("LabexAgent.iss must not contain forbidden pattern %q", forbidden)
		}
	}

	// 注释里说明 .lnk.lnk 的成因是允许的；只有真正的指令行不能带 .lnk 后缀。
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, ";") {
			continue
		}
		if strings.HasPrefix(strings.ToLower(trimmed), "name:") &&
			strings.Contains(trimmed, `LabexAgent.lnk`) {
			t.Fatalf("icon directive must omit the .lnk suffix (Setup appends it): %q", trimmed)
		}
	}

	// 用户数据目录可以出现在默认值与校验逻辑里，但绝不能作为安装器的
	// 创建、写入或卸载删除目标——卸载保留数据是明确的契约。
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, ";") {
			continue
		}
		lower := strings.ToLower(trimmed)
		if !strings.Contains(lower, `{localappdata}\labexagent`) {
			continue
		}
		for _, section := range []string{"name:", "destdir:", "destname:"} {
			if strings.HasPrefix(lower, section) {
				t.Fatalf("installer must not target user data dir in [Dirs]/[Files]: %q", trimmed)
			}
		}
	}
	if strings.Contains(text, "[UninstallDelete]") {
		t.Fatal("installer must not declare [UninstallDelete]: uninstall keeps user data")
	}
}

// TestWindowsInstallerStateDirContract 校验存储位置选择器的接线。
//
// 安装器把选择结果写进 {app}\state-dir.txt，daemon 从可执行文件同目录读回；
// 用文件而不是环境变量，是因为 Explorer 对 HKCU\Environment 有缓存，
// 装完立刻点快捷方式会读到旧值，导致 GUI 与 CLI 落在两个状态目录。
func TestWindowsInstallerStateDirContract(t *testing.T) {
	issPath := filepath.Join("..", "..", "..", "deploy", "windows", "desktop", "LabexAgent.iss")
	raw, err := os.ReadFile(issPath)
	if err != nil {
		t.Fatalf("read %s: %v", issPath, err)
	}
	text := string(raw)

	for _, required := range []string{
		"CreateInputDirPage",
		`Software\LabexAgent`,
		`ValueName: "StateDir"`,
		"{param:DATADIR|}",
		"autostart",
		`ValueName: "LabexAgent"`,
		"desktopicon",
		// 用户需要一个正常卸载入口，而不是去双击 unins000.exe。
		"{uninstallexe}",
		// 程序安装位置由用户决定。
		"DisableDirPage=no",
	} {
		if !strings.Contains(text, required) {
			t.Fatalf("LabexAgent.iss missing state-dir wiring %q", required)
		}
	}

	// 自启项必须指向 desktop-service（登录后只跑后台同步），不是 GUI。
	if !strings.Contains(text, `desktop-service"`) {
		t.Fatal("autostart must launch desktop-service, not the GUI")
	}

	// 存储位置必须走注册表：Inno 的 Pascal 脚本没有 UTF-8 写文件 API，
	// 用 SaveStringToFile 会让中文路径变成乱码目录。注释里解释成因是允许的。
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, ";") {
			continue
		}
		if strings.Contains(trimmed, "SaveStringToFile") {
			t.Fatalf("installer must not use SaveStringToFile for the state dir (ANSI-encoded Chinese paths become mojibake): %q", trimmed)
		}
	}
}
