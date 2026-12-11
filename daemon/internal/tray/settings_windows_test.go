//go:build windows

package tray

import (
	"errors"
	"strings"
	"testing"
)

// withStubbedAutoStartRegistry 替换注册表出口与可执行文件路径，测试不碰真实 HKCU。
func withStubbedAutoStartRegistry(t *testing.T, exe string, exeErr error) *[]string {
	t.Helper()
	writes := &[]string{}
	prevSet, prevDelete, prevExe := registrySetAutoStart, registryDeleteAutoStart, executablePath
	registrySetAutoStart = func(value string) error {
		*writes = append(*writes, "set:"+value)
		return nil
	}
	registryDeleteAutoStart = func() error {
		*writes = append(*writes, "delete")
		return nil
	}
	executablePath = func() (string, error) { return exe, exeErr }
	t.Cleanup(func() {
		registrySetAutoStart, registryDeleteAutoStart, executablePath = prevSet, prevDelete, prevExe
	})
	return writes
}

// TestAutoStartCommandMatchesInstallerFormat 钉死自启值与安装器同形：
// 带引号的绝对路径 + desktop-service。
//
// 安装器（LabexAgent.iss 的 Run 项）写的是 `"{app}\labex-daemon.exe" desktop-service`。
// 裸文件名只按 system32 与 PATH 解析，安装目录不在 PATH 上时登录不会启动；
// 路径加引号是因为它可能含空格。值里的反斜杠必须原样保留——用 %q 会把每个
// 反斜杠转义成两个，Windows 会把它当成不存在的路径。
func TestAutoStartCommandMatchesInstallerFormat(t *testing.T) {
	exe := `C:\Program Files\LabexAgent\labex-daemon.exe`
	writes := withStubbedAutoStartRegistry(t, exe, nil)

	if err := (platformSettingsRegistry{}).writeAutoStart(true); err != nil {
		t.Fatalf("writeAutoStart(true): %v", err)
	}
	if len(*writes) != 1 {
		t.Fatalf("必须只写一次注册表：%+v", *writes)
	}
	value := strings.TrimPrefix((*writes)[0], "set:")
	want := `"` + exe + `" desktop-service`
	if value != want {
		t.Fatalf("自启值 = %q，期望 %q（与安装器同形）", value, want)
	}
	if !strings.HasPrefix(value, `"`) || !strings.Contains(value, exe) ||
		!strings.HasSuffix(value, `" desktop-service`) {
		t.Fatalf("自启值必须以引号开头、含绝对路径、以 desktop-service 结尾：%q", value)
	}
	if strings.Contains(value, `\\`) {
		t.Fatalf("反斜杠必须原样保留，%q 出现了转义后的双反斜杠", value)
	}
}

// TestAutoStartWriteFailsWithoutTouchingRegistryWhenPathUnavailable 验证取不到
// 可执行文件路径时如实返回错误，并且完全没有碰注册表。
func TestAutoStartWriteFailsWithoutTouchingRegistryWhenPathUnavailable(t *testing.T) {
	writes := withStubbedAutoStartRegistry(t, "", errors.New("executable path unavailable"))

	err := (platformSettingsRegistry{}).writeAutoStart(true)
	if err == nil {
		t.Fatal("取路径失败必须返回错误，不能静默写一个不可用的值")
	}
	if !strings.Contains(err.Error(), "executable path unavailable") {
		t.Fatalf("必须保留底层原因供日志排查：%v", err)
	}
	if len(*writes) != 0 {
		t.Fatalf("取路径失败时不得碰注册表：%+v", *writes)
	}
}

// TestAutoStartDisableDeletesRegistryValue 验证关闭自启走删除分支。
func TestAutoStartDisableDeletesRegistryValue(t *testing.T) {
	writes := withStubbedAutoStartRegistry(t, `C:\app\labex-daemon.exe`, nil)

	if err := (platformSettingsRegistry{}).writeAutoStart(false); err != nil {
		t.Fatalf("writeAutoStart(false): %v", err)
	}
	if len(*writes) != 1 || (*writes)[0] != "delete" {
		t.Fatalf("关闭自启必须删除注册表值：%+v", *writes)
	}
}
