// 唯一职责（runner.go）：执行流程骨架（校验 → 启动 → 采集 → 终态），平台差异由 platformProcess 承接。
//
// 本文件不判断"这条命令是否有权限执行"。D2 规则执法未实现前，
// 该执行器只能通过内部窄接口被测试或未来的受控调用方使用，未接入任何 cmd.request 派发链路。
package exec

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Run 执行一条命令并返回终态。
//
// 返回值语义：
//   - 执行完成（含非零退出、超时、取消）→ (Result, nil)；
//   - 无法执行（平台不支持、请求非法、工作目录不可用、启动失败）→ (Result{}, error)。
//
// 超时与取消是终态而非错误：它们是受控行为，调用方需要区分"命令自己失败"与"我们杀了它"。
func Run(ctx context.Context, req Request) (Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	limits := req.Limits.Normalize()
	if err := validate(req, limits); err != nil {
		return Result{}, err
	}
	if !Supported() {
		return Result{}, ErrUnsupportedPlatform
	}
	if err := ensureDirectory(req.WorkingDir); err != nil {
		return Result{}, err
	}

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = limits.DefaultTimeout
	}
	maxOutput := limits.MaxOutputBytes
	if req.MaxOutputBytes > 0 {
		maxOutput = req.MaxOutputBytes
	}

	started := time.Now()
	proc, err := startProcess(processSpec{
		CommandLine: req.CommandLine,
		WorkingDir:  req.WorkingDir,
		Shell:       normalizeShell(req.Shell),
	})
	if err != nil {
		return Result{}, fmt.Errorf("启动命令失败：%w", err)
	}
	defer proc.Close()

	collector := newCollector(maxOutput, limits.MaxTotalOutputBytes)
	var readers sync.WaitGroup
	readers.Add(2)
	go func() { defer readers.Done(); collector.drain(StreamStdout, proc.Stdout()) }()
	go func() { defer readers.Done(); collector.drain(StreamStderr, proc.Stderr()) }()

	exited := make(chan int, 1)
	go func() {
		code, waitErr := proc.Wait()
		if waitErr != nil {
			code = -1
		}
		exited <- code
	}()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	status := ExitStatusExited
	code := 0
	select {
	case code = <-exited:
	case <-ctx.Done():
		status = ExitStatusCancelled
		code = -1
		proc.Terminate()
	case <-timer.C:
		status = ExitStatusTimedOut
		code = -1
		proc.Terminate()
	}

	if status != ExitStatusExited {
		// 击杀后仍要收尸：等待进程树真正退出，避免子进程变成孤儿继续写盘。
		waitExit(exited, limits.KillGrace)
	}
	waitReaders(&readers, limits.KillGrace, proc.CloseStreams)

	stdout, stderr, truncated, total := collector.snapshot()
	return Result{
		CommandID:  req.CommandID,
		ExitStatus: status,
		ExitCode:   code,
		Stdout:     stdout,
		Stderr:     stderr,
		Truncated:  truncated,
		TotalBytes: total,
		Duration:   time.Since(started),
	}, nil
}

// waitExit 在宽限期内等待被击杀的进程退出；超时则放弃等待（进程树已由 Job Object 终止）。
func waitExit(exited <-chan int, grace time.Duration) {
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-exited:
	case <-timer.C:
	}
}

// waitReaders 等两路输出读完，但不会无限期等。
//
// 为什么必须有上限：被杀掉的进程若还有孙进程握着管道写端，读取端永远等不到 EOF。
// 而 Windows 上 CloseHandle 对正在阻塞的同步 ReadFile 不保证生效（实测依赖时序），
// 因此"强制关闭读端"只是尽力而为，不能把 Run 的返回寄托在它一定成功上。
//
// 超时后直接放弃等待：collector 由互斥锁保护，snapshot 仍是安全的一致快照；
// 残留的 drain 协程会在管道最终关闭时自行退出。
func waitReaders(readers *sync.WaitGroup, grace time.Duration, forceClose func()) {
	done := make(chan struct{})
	go func() {
		readers.Wait()
		close(done)
	}()
	if waitOrTimeout(done, grace) {
		return
	}
	forceClose()
	// 给强制关闭一个宽限期；仍不退出就放弃，绝不在这里无限阻塞。
	waitOrTimeout(done, grace)
}

// waitOrTimeout 在超时内等待 done 关闭，返回是否已完成。
func waitOrTimeout(done <-chan struct{}, limit time.Duration) bool {
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	}
}

func validate(req Request, limits Limits) error {
	if strings.TrimSpace(req.CommandID) == "" {
		return fmt.Errorf("%w：缺少 commandId", ErrInvalidRequest)
	}
	if strings.TrimSpace(req.CommandLine) == "" {
		return fmt.Errorf("%w：缺少命令文本", ErrInvalidRequest)
	}
	if req.Timeout < 0 {
		return fmt.Errorf("%w：timeout 不能为负", ErrInvalidRequest)
	}
	if req.Timeout > limits.MaxTimeout {
		return fmt.Errorf("%w：timeout %s 超过上限 %s", ErrInvalidRequest, req.Timeout, limits.MaxTimeout)
	}
	if req.ChunkPayloadMax < 0 {
		return fmt.Errorf("%w：分片上限不能为负", ErrInvalidRequest)
	}
	if req.Shell != "" && req.Shell != ShellPowerShell && req.Shell != ShellCmd {
		return fmt.Errorf("%w：未知 shell %q", ErrInvalidRequest, req.Shell)
	}
	return nil
}

func normalizeShell(shell ShellKind) ShellKind {
	if shell == "" {
		return ShellPowerShell
	}
	return shell
}

func ensureDirectory(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return fmt.Errorf("%w：未指定工作目录", ErrWorkingDirectory)
	}
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("%w：%s", ErrWorkingDirectory, dir)
	}
	if !info.IsDir() {
		return fmt.Errorf("%w：%s 不是目录", ErrWorkingDirectory, dir)
	}
	return nil
}

// collector 采集两路输出：各自保留前 maxOutput 字节的可读前缀，
// 同时统计真实总量并给出截断标记。
type collector struct {
	mu       sync.Mutex
	maxEach  int
	maxTotal int64
	total    int64
	trunc    bool
	buffers  map[Stream]*strings.Builder
}

func newCollector(maxEach int, maxTotal int64) *collector {
	return &collector{
		maxEach:  maxEach,
		maxTotal: maxTotal,
		buffers: map[Stream]*strings.Builder{
			StreamStdout: {},
			StreamStderr: {},
		},
	}
}

func (c *collector) drain(stream Stream, reader io.Reader) {
	if reader == nil {
		return
	}
	buf := make([]byte, 16*1024)
	for {
		n, err := reader.Read(buf)
		if n > 0 {
			c.append(stream, buf[:n])
		}
		if err != nil {
			return
		}
	}
}

func (c *collector) append(stream Stream, data []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.total += int64(len(data))
	if c.maxTotal > 0 && c.total > c.maxTotal {
		c.trunc = true
	}
	builder := c.buffers[stream]
	room := c.maxEach - builder.Len()
	if room <= 0 {
		c.trunc = true
		return
	}
	if len(data) > room {
		builder.Write(data[:room])
		c.trunc = true
		return
	}
	builder.Write(data)
}

func (c *collector) snapshot() (string, string, bool, int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return trimToRuneBoundary(c.buffers[StreamStdout].String()),
		trimToRuneBoundary(c.buffers[StreamStderr].String()), c.trunc, c.total
}

// trimToRuneBoundary 去掉尾部被截断的半个字符。
//
// 上限按字节计数，落点可能在多字节字符中间；把半个字符返回给调用方，
// 无论落 Part 还是展示都是坏字符，这里直接弃掉这 1–3 个字节。
func trimToRuneBoundary(value string) string {
	if utf8.ValidString(value) {
		return value
	}
	for len(value) > 0 {
		value = value[:len(value)-1]
		if utf8.ValidString(value) {
			return value
		}
	}
	return ""
}
