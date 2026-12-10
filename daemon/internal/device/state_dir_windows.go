//go:build windows

package device

import (
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"golang.org/x/sys/windows/registry"
)

// installedMarkerName 是 Inno Setup 写在安装目录里的卸载数据文件名。
//
// 用它判断「当前进程是不是安装器装出来的那一份」：注册表里的 StateDir 描述的是
// 已安装应用的数据位置，从别处运行的二进制（开发构建、go test 的临时二进制）
// 没有资格读它。少了这层判断，测试用 LOCALAPPDATA 做的隔离会被一次真实安装
// 覆盖掉——测试会去操作真实用户目录，表现为「已有另一个 daemon 在运行」。
const installedMarkerName = "unins000.dat"

// readStateDirRegistry 读安装器写入的状态目录；不适用时返回空串。
func readStateDirRegistry() string {
	if !runningFromInstallDir() {
		return ""
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, StateDirRegistryPath, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer key.Close()

	value, _, err := key.GetStringValue(StateDirRegistryValue)
	if err != nil {
		return ""
	}
	return normalizeStateDir(value)
}

// runningFromInstallDir 报告当前可执行文件是否位于安装器安装的目录。
func runningFromInstallDir() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	_, err = os.Stat(filepath.Join(filepath.Dir(exe), installedMarkerName))
	return err == nil
}

// normalizeStateDir 校验并规范化安装器写入的路径。
//
// 只接受绝对路径：相对路径会随进程工作目录漂移，导致同一台机器出现多个
// 状态目录。空串或非法值返回空串，调用方回落到默认位置。
func normalizeStateDir(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || !filepath.IsAbs(trimmed) {
		return ""
	}
	return filepath.Clean(trimmed)
}

func isValidUTF8(b []byte) bool { return utf8.Valid(b) }
