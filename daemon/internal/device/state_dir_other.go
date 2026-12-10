//go:build !windows

package device

import (
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// readStateDirRegistry 在非 Windows 平台没有注册表，恒返回空串。
//
// Linux 用 LABEX_AGENT_STATE_DIR 或 XDG 默认位置；安装器只在 Windows 上
// 提供存储位置选择。
func readStateDirRegistry() string { return "" }

// runningFromInstallDir 在非 Windows 平台恒为 false。
func runningFromInstallDir() bool { return false }

// normalizeStateDir 校验并规范化安装器写入的路径。
func normalizeStateDir(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || !filepath.IsAbs(trimmed) {
		return ""
	}
	return filepath.Clean(trimmed)
}

func isValidUTF8(b []byte) bool { return utf8.Valid(b) }
