// Package exec 实现 D3 本机执行层：进程启动、超时/取消、Windows 进程树清理、
// stdout/stderr 采集与按协议需��的分片输出。
//
// 唯一职责（limits.go）：集中定义执行层可调上限与协议分片常量，供其余文件共用。
package exec

import "time"

// Limits 是可调的执行资源上限。零值经 Normalize 回落到默认值，
// 生产默认值集中在此，不在调用点散落字面量。
type Limits struct {
	// DefaultTimeout 是命令未显式声明超时时的上限（规划 §7：L3 单命令默认 10 分钟）。
	DefaultTimeout time.Duration
	// MaxTimeout 是单条命令允许声明的超时上限，防止一条请求长期占住执行槽。
	MaxTimeout time.Duration
	// KillGrace 是 TerminateJobObject 之后等待进程树退出的宽限期。
	KillGrace time.Duration
	// MaxOutputBytes 是单条命令保留在内存里的可见输出上限（stdout 与 stderr 各自计量）。
	MaxOutputBytes int
	// MaxTotalOutputBytes 是单条命令读到的原始字节总量上限；超过即停止读取并标记截断，
	// 避免一条无限输出的命令把 daemon 内存吃光。
	MaxTotalOutputBytes int64
}

// DefaultLimits 返回生产默认值。
func DefaultLimits() Limits {
	return Limits{
		DefaultTimeout:      10 * time.Minute,
		MaxTimeout:          60 * time.Minute,
		KillGrace:           3 * time.Second,
		MaxOutputBytes:      60 * 1024,
		MaxTotalOutputBytes: 8 * 1024 * 1024,
	}
}

// Normalize 把非法值（0 或负数）回落到默认值。
func (l Limits) Normalize() Limits {
	defaults := DefaultLimits()
	if l.DefaultTimeout <= 0 {
		l.DefaultTimeout = defaults.DefaultTimeout
	}
	if l.MaxTimeout <= 0 {
		l.MaxTimeout = defaults.MaxTimeout
	}
	if l.KillGrace <= 0 {
		l.KillGrace = defaults.KillGrace
	}
	if l.MaxOutputBytes <= 0 {
		l.MaxOutputBytes = defaults.MaxOutputBytes
	}
	if l.MaxTotalOutputBytes <= 0 {
		l.MaxTotalOutputBytes = defaults.MaxTotalOutputBytes
	}
	return l
}

// 协议常量（WSS 协议 §3/§4.2）：cmd.output 每片载荷 ≤ 32KB，单消息 ≤ 256KB。
// 只在这里定义一次，序列化层与测试共同引用。
const (
	// ChunkPayloadMaxBytes 是 cmd.output 单片 data 的字节上限。
	ChunkPayloadMaxBytes = 32 * 1024
	// MaxMessageBytes 是 WSS 单消息硬上限，分片帧的 JSON 开销必须落在其内。
	MaxMessageBytes = 256 * 1024
)

// Stream 标识输出来自哪一路。取值与 cmd.output.stream 一致。
type Stream string

const (
	StreamStdout Stream = "stdout"
	StreamStderr Stream = "stderr"
)

// ExitStatus 是命令的终态分类，对应 cmd.result.killed_by 的语义。
type ExitStatus string

const (
	// ExitStatusExited 表示进程自行结束（退出码可能是非零，那是业务失败不是执行失败）。
	ExitStatusExited ExitStatus = "exited"
	// ExitStatusTimedOut 表示超时后被击杀（killed_by=timeout）。
	ExitStatusTimedOut ExitStatus = "timeout"
	// ExitStatusCancelled 表示被取消后击杀（killed_by=user）。
	ExitStatusCancelled ExitStatus = "cancelled"
)

// ShellKind 选择命令解释器。Windows 上只有 PowerShell 与 cmd 两种受支持形态；
// 具体可执行文件路径由平台文件解析，不在调用点硬编码。
type ShellKind string

const (
	// ShellPowerShell 走 powershell.exe -NoProfile -NonInteractive -Command。
	ShellPowerShell ShellKind = "powershell"
	// ShellCmd 走 cmd.exe /d /s /c。
	ShellCmd ShellKind = "cmd"
)
