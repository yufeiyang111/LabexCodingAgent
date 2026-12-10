package device

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// StateDirRegistryPath 是安装器写入「数据存储位置」的注册表键。
//
// 用注册表而不是文件，是因为 Inno Setup 6 的 Pascal 脚本没有 UTF-8 写文件 API：
// SaveStringToFile 按 ANSI 代码页写，Go 按 UTF-8 读，中文路径会变成乱码目录
// （实测 D:\ai\某中文目录 被创建成 D:\ai\乱码 副本）。注册表是 Unicode，
// 不受代码页影响。
const (
	StateDirRegistryPath  = `Software\LabexAgent`
	StateDirRegistryValue = "StateDir"
)

// legacyStateDirSidecar 是早期版本写在安装目录里的指针文件名。
//
// 只读不写：保留它是为了让已经用旧安装器选过路径的用户不必重装。
// 内容非法 UTF-8（旧安装器用 ANSI 写入的中文路径）时忽略。
const legacyStateDirSidecar = "state-dir.txt"

var (
	installedOnce sync.Once
	installedDir  string
)

// installedStateDir 返回安装器记录的状态目录；没有记录时返回空串。
//
// 只解析一次：这个值在进程生命周期内不会变，而 DefaultStateDir 被调用得很频繁。
func installedStateDir() string {
	installedOnce.Do(func() {
		if dir := readStateDirRegistry(); dir != "" {
			installedDir = dir
			return
		}
		installedDir = readLegacyStateDirSidecar()
	})
	return installedDir
}

// readLegacyStateDirSidecar 读旧版安装目录里的 state-dir.txt。
func readLegacyStateDirSidecar() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	content, err := os.ReadFile(filepath.Join(filepath.Dir(exe), legacyStateDirSidecar))
	if err != nil {
		return ""
	}
	return decodeStateDirSidecar(content)
}

// decodeStateDirSidecar 把 sidecar 内容解成路径，损坏或为空时返回空串。
func decodeStateDirSidecar(content []byte) string {
	raw := stripBOM(content)
	if !isValidUTF8(raw) {
		// 旧安装器用 ANSI 代码页写入，中文路径会变成非法 UTF-8 字节。
		// 不猜测原始编码：猜错会指向一个同样错误的目录。
		return ""
	}
	return strings.TrimSpace(string(raw))
}
