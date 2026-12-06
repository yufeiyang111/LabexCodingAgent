//go:build !windows

// 唯一职责（platform_unsupported.go）：对非 Windows 平台显式返回"不支持"，不做降级执行。
//
// 规划文档规定的路线是 Windows 优先、Linux 次之（v2 验收）、macOS 延后（NG-08）。
// Linux 能编译不等于该平台的执行语义已验收（进程树、编码、文件锁行为都未验证），
// 因此这里 fail-closed，而不是用 os/exec 拼一个"看起来能用"的实现。
package exec

import (
	"errors"
	"io"
	"runtime"
)

const platformOS = runtime.GOOS

// platformSupported 声明当前平台是否有本机执行实现。
const platformSupported = false

type processSpec struct {
	CommandLine string
	WorkingDir  string
	Shell       ShellKind
}

// platformProcess 在未支持平台上不存在可用的进程句柄。
type platformProcess struct{}

func startProcess(processSpec) (*platformProcess, error) {
	return nil, ErrUnsupportedPlatform
}

func (*platformProcess) Stdout() io.Reader { return nil }

func (*platformProcess) Stderr() io.Reader { return nil }

func (*platformProcess) Wait() (int, error) {
	return -1, errors.New("unsupported platform")
}

func (*platformProcess) Terminate() {}

func (*platformProcess) CloseStreams() {}

func (*platformProcess) Close() {}

// processAlive 在未支持平台上无法判定存活，按"已退出"处理（测试会 Skip）。
func processAlive(int) bool { return false }
