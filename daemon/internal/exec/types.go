// 唯一职责（types.go）：定义执行请求、执行结果与分片值对象，不含平台实现。
package exec

import (
	"errors"
	"time"
)

var (
	// ErrUnsupportedPlatform 表示当前 OS 没有受支持的本机执行实现。
	ErrUnsupportedPlatform = errors.New("本机命令执行在当前平台不受支持（D3 仅实现 Windows）")
	// ErrInvalidRequest 表示请求缺少必需字段或参数非法。
	ErrInvalidRequest = errors.New("命令执行请求不合法")
	// ErrWorkingDirectory 表示工作目录不存在或不是目录。
	ErrWorkingDirectory = errors.New("命令工作目录不可用")
)

// Request 是一次受控执行的输入。
//
// 它刻意不携带任何权限判定结果：D2 规则执法尚未实现，
// 本结构体不是"已授权"的证明，调用方不得据此绕过规则层。
type Request struct {
	// CommandID 是幂等键，同时作为分片与结果的归属标识。
	CommandID string
	// CommandLine 是交给解释器执行的命令文本。
	CommandLine string
	// WorkingDir 是进程工作目录，必须已存在。
	WorkingDir string
	// Shell 选择解释器；零值等价于 ShellPowerShell。
	Shell ShellKind
	// Timeout 是本次执行上限；零值回落到 Limits.DefaultTimeout。
	Timeout time.Duration
	// Limits 是资源上限；零值经 Normalize 回落默认。
	Limits Limits
	// MaxOutputBytes 覆盖 Limits.MaxOutputBytes（>0 时生效）。
	MaxOutputBytes int
	// ChunkPayloadMax 是本条命令的分片载荷上限（>0 时生效，否则用协议常量）。
	ChunkPayloadMax int
}

// Result 是一次执行的终态。
type Result struct {
	CommandID  string
	ExitStatus ExitStatus
	// ExitCode 仅在 ExitStatusExited 时有意义；被击杀时为 -1。
	ExitCode int
	// Stdout / Stderr 是未截断的可见前缀（各自不超过 MaxOutputBytes）。
	Stdout string
	Stderr string
	// Truncated 表示任一路输出超过上限，可见内容只是前缀。
	Truncated bool
	// TotalBytes 是两路读到的原始字节总量。
	TotalBytes int64
	// Duration 是自进程启动到终态的耗时。
	Duration time.Duration
}

// Chunk 是一条 cmd.output 分片。Data 是按 UTF-8 边界切出的原文片段。
type Chunk struct {
	CommandID string
	Seq       int
	Stream    Stream
	Data      string
}
