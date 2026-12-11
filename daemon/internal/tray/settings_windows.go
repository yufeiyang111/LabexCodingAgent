//go:build windows

package tray

import (
	"errors"
	"os"
	"strings"

	"golang.org/x/sys/windows/registry"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
)

const (
	autoStartSupported = true
	stateDirSupported  = true

	autoStartRegistryPath  = `Software\Microsoft\Windows\CurrentVersion\Run`
	autoStartRegistryValue = "LabexAgent"
)

// executablePath 取当前进程可执行文件路径；测试替换它以覆盖「取不到路径」。
var executablePath = os.Executable

// registrySetAutoStart / registryDeleteAutoStart 是 Run 键的唯一写出口。
//
// 抽成变量只为让测试能断言「取不到可执行文件路径时完全没有碰注册表」，
// 单测不允许写真实 HKCU。
var (
	registrySetAutoStart    = setAutoStartValue
	registryDeleteAutoStart = deleteAutoStartValue
)

// autoStartCommand 返回开机自启写入的命令：`"<当前 labex-daemon 绝对路径>" desktop-service`。
//
// 格式与安装器（LabexAgent.iss 的 Run 项）一致。裸文件名只按 system32 与 PATH 解析，
// 安装目录不在 PATH 上时登录不会启动；路径加引号是因为它可能含空格。
// 反斜杠原样保留：fmt 的 %q 会把每个反斜杠转义成两个，Windows 会把它当成不存在的路径。
func autoStartCommand() (string, error) {
	exe, err := executablePath()
	if err != nil {
		return "", err
	}
	return `"` + exe + `" desktop-service`, nil
}

type platformSettingsRegistry struct{}

func (platformSettingsRegistry) readAutoStart() (bool, error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, autoStartRegistryPath, registry.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	defer key.Close()

	value, _, err := key.GetStringValue(autoStartRegistryValue)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return strings.TrimSpace(value) != "", nil
}

// writeAutoStart 先拼命令再碰注册表：取不到可执行文件路径时如实返回错误，
// 不写任何值（静默写裸文件名会把安装器写好的可用值覆盖成不可用的）。
func (platformSettingsRegistry) writeAutoStart(enabled bool) error {
	if !enabled {
		return registryDeleteAutoStart()
	}
	command, err := autoStartCommand()
	if err != nil {
		return err
	}
	return registrySetAutoStart(command)
}

func setAutoStartValue(value string) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, autoStartRegistryPath, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	return key.SetStringValue(autoStartRegistryValue, value)
}

func deleteAutoStartValue() error {
	key, err := registry.OpenKey(registry.CURRENT_USER, autoStartRegistryPath, registry.SET_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return err
	}
	defer key.Close()
	if err := key.DeleteValue(autoStartRegistryValue); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}

// writeStateDir 写安装器使用的同一个注册表值；运行中的 service 不热切换。
func (platformSettingsRegistry) writeStateDir(dir string) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, device.StateDirRegistryPath, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	return key.SetStringValue(device.StateDirRegistryValue, dir)
}
