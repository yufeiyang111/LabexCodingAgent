//go:build !windows

package tray

import "errors"

const (
	autoStartSupported = false
	stateDirSupported  = false
)

var errSettingsUnsupported = errors.New("当前平台不支持注册表设置")

type platformSettingsRegistry struct{}

func (platformSettingsRegistry) readAutoStart() (bool, error) { return false, nil }

func (platformSettingsRegistry) writeAutoStart(bool) error { return errSettingsUnsupported }

func (platformSettingsRegistry) writeStateDir(string) error { return errSettingsUnsupported }
