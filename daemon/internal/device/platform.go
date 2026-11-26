package device

import (
	"os"
	"runtime"
)

// osHostname 包一层 os.Hostname，让测试可以在不碰真实主机名的前提下替换。
func osHostname() (string, error) {
	return os.Hostname()
}

// osVersion 返回一个可读的平台标识。
//
// 不追求精确（Windows 内部版本号 / Linux 发行版名都要额外系统调用或读文件），
// 它只用于设备列表里区分"两台同主机名的机器"。把它做成精确值需要平台特定代码，
// 而收益只是展示更细。
func osVersion() string {
	return runtime.GOOS + "/" + runtime.GOARCH
}
