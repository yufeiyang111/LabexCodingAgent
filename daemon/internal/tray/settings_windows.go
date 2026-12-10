//go:build windows

package tray

import (
	"errors"
	"strings"

	"golang.org/x/sys/windows/registry"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
)

const (
	autoStartSupported = true
	stateDirSupported  = true

	autoStartRegistryPath  = `Software\Microsoft\Windows\CurrentVersion\Run`
	autoStartRegistryValue = "LabexAgent"
	// autoStartCommand 是开机自启写入的命令（设计 §6.3）。
	autoStartCommand = "labex-daemon.exe desktop-service"
)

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

func (platformSettingsRegistry) writeAutoStart(enabled bool) error {
	if !enabled {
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

	key, _, err := registry.CreateKey(registry.CURRENT_USER, autoStartRegistryPath, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	return key.SetStringValue(autoStartRegistryValue, autoStartCommand)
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
