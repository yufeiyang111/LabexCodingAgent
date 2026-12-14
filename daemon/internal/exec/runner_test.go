package exec

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

// 这些回归测试固定 D3 执行层的关键语义：进程树清理、超时击杀、取消、
// stdout/stderr 分离、输出上限与分片边界。它们不经过任何网络派发链路。

func requireWindows(t *testing.T) {
	t.Helper()
	if !Supported() {
		t.Skip("D3 执行层当前仅声明 Windows 支持；非 Windows 平台应显式返回不支持")
	}
}

func defaultRequest(t *testing.T, command string, limits Limits) Request {
	t.Helper()
	return Request{
		CommandID:       "cmd-test",
		CommandLine:     command,
		WorkingDir:      t.TempDir(),
		Timeout:         30 * time.Second,
		Limits:          limits,
		MaxOutputBytes:  1 << 20,
		ChunkPayloadMax: 1024,
	}
}

func TestSupportedIsWindowsOnly(t *testing.T) {
	if Supported() != (PlatformOS == "windows") {
		t.Fatalf("Supported 必须精确等于平台声明：PlatformOS=%s", PlatformOS)
	}
}

func TestUnsupportedPlatformFailsClosed(t *testing.T) {
	if Supported() {
		t.Skip("Windows 上该分支不适用")
	}
	_, err := Run(context.Background(), defaultRequest(t, "echo hi", DefaultLimits()))
	if !errors.Is(err, ErrUnsupportedPlatform) {
		t.Fatalf("非 Windows 必须返回 ErrUnsupportedPlatform，got %v", err)
	}
}

func TestRunCapturesStdoutAndStderrSeparately(t *testing.T) {
	requireWindows(t)
	req := defaultRequest(t, "echo out-line; [Console]::Error.WriteLine('err-line')", DefaultLimits())
	req.Shell = ShellPowerShell
	result, err := Run(context.Background(), req)
	if err != nil {
		t.Fatalf("Run 失败：%v", err)
	}
	if result.ExitCode != 0 {
		t.Fatalf("期望退出码 0，got %d (%s)", result.ExitCode, result.Stderr)
	}
	if !strings.Contains(result.Stdout, "out-line") {
		t.Fatalf("stdout 未采集到：%q", result.Stdout)
	}
	if strings.Contains(result.Stdout, "err-line") {
		t.Fatalf("stderr 不得混入 stdout：%q", result.Stdout)
	}
	if !strings.Contains(result.Stderr, "err-line") {
		t.Fatalf("stderr 未采集到：%q", result.Stderr)
	}
	if result.ExitStatus != ExitStatusExited {
		t.Fatalf("期望 ExitStatusExited，got %s", result.ExitStatus)
	}
}

func TestRunReportsNonZeroExitCode(t *testing.T) {
	requireWindows(t)
	req := defaultRequest(t, "exit 7", DefaultLimits())
	result, err := Run(context.Background(), req)
	if err != nil {
		t.Fatalf("非零退出不应是执行错误：%v", err)
	}
	if result.ExitCode != 7 {
		t.Fatalf("期望退出码 7，got %d", result.ExitCode)
	}
	if result.ExitStatus != ExitStatusExited {
		t.Fatalf("期望 ExitStatusExited，got %s", result.ExitStatus)
	}
}

func TestRunTimeoutKillsProcessTree(t *testing.T) {
	requireWindows(t)
	// 父进程派生一个长时间睡眠的子进程，并把它的 PID 写到 stdout：
	// 超时后若只杀父进程，子进程会继续存活。
	script := `$p = Start-Process -PassThru -NoNewWindow powershell -ArgumentList '-NoProfile','-Command','Start-Sleep -Seconds 60'
Write-Output "CHILD=$($p.Id)"
Start-Sleep -Seconds 60`
	req := defaultRequest(t, script, DefaultLimits())
	req.Timeout = 8 * time.Second
	started := time.Now()
	result, err := Run(context.Background(), req)
	if err != nil {
		t.Fatalf("超时是终态而非错误：%v", err)
	}
	if result.ExitStatus != ExitStatusTimedOut {
		t.Fatalf("期望 ExitStatusTimedOut，got %s", result.ExitStatus)
	}
	if elapsed := time.Since(started); elapsed > 30*time.Second {
		t.Fatalf("超时击杀耗时过长：%s", elapsed)
	}
	childPID := parseChildPID(t, result.Stdout)
	if childPID == 0 {
		t.Fatalf("测试脚本未输出子进程 PID：%q", result.Stdout)
	}
	if processAlive(childPID) {
		t.Fatalf("超时后子进程 %d 仍存活：进程树未被清理", childPID)
	}
}

func TestRunCancelKillsProcessTree(t *testing.T) {
	requireWindows(t)
	readyFile := filepath.Join(t.TempDir(), "child-ready")
	script := fmt.Sprintf(`$p = Start-Process -PassThru -NoNewWindow powershell -ArgumentList '-NoProfile','-Command','Start-Sleep -Seconds 60'
Write-Output "CHILD=$($p.Id)"
[Console]::Out.Flush()
[System.IO.File]::WriteAllText('%s', 'ok')
Start-Sleep -Seconds 60`, strings.ReplaceAll(readyFile, "'", "''"))
	req := defaultRequest(t, script, DefaultLimits())
	req.Timeout = 60 * time.Second

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		deadline := time.Now().Add(20 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(readyFile); err == nil {
				time.Sleep(250 * time.Millisecond)
				cancel()
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		cancel()
	}()

	result, err := Run(ctx, req)
	if err != nil {
		t.Fatalf("取消是终态而非错误：%v", err)
	}
	if result.ExitStatus != ExitStatusCancelled {
		t.Fatalf("期望 ExitStatusCancelled，got %s", result.ExitStatus)
	}
	childPID := parseChildPID(t, result.Stdout)
	if childPID == 0 {
		t.Fatalf("测试脚本未输出子进程 PID：%q", result.Stdout)
	}
	if processAlive(childPID) {
		t.Fatalf("取消后子进程 %d 仍存活：进程树未被清理", childPID)
	}
}

func TestRunRejectsMissingWorkingDirectory(t *testing.T) {
	requireWindows(t)
	req := defaultRequest(t, "echo hi", DefaultLimits())
	req.WorkingDir = req.WorkingDir + `\missing-subdir`
	_, err := Run(context.Background(), req)
	if !errors.Is(err, ErrWorkingDirectory) {
		t.Fatalf("期望 ErrWorkingDirectory，got %v", err)
	}
}

func TestRunRejectsInvalidTimeout(t *testing.T) {
	req := defaultRequest(t, "echo hi", DefaultLimits())
	req.Timeout = -time.Second
	_, err := Run(context.Background(), req)
	if !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("期望 ErrInvalidRequest，got %v", err)
	}
}

func TestRunRejectsTimeoutAboveCeiling(t *testing.T) {
	limits := DefaultLimits()
	req := defaultRequest(t, "echo hi", limits)
	req.Timeout = limits.MaxTimeout + time.Minute
	_, err := Run(context.Background(), req)
	if !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("期望 ErrInvalidRequest，got %v", err)
	}
}

func TestRunTruncatesOutputAtLimit(t *testing.T) {
	requireWindows(t)
	limits := DefaultLimits()
	req := defaultRequest(t, `for ($i = 0; $i -lt 3000; $i++) { Write-Output '0123456789' }`, limits)
	req.MaxOutputBytes = 4096
	result, err := Run(context.Background(), req)
	if err != nil {
		t.Fatalf("Run 失败：%v", err)
	}
	if !result.Truncated {
		t.Fatal("超过上限的输出必须标记 Truncated")
	}
	if len(result.Stdout) > 4096 {
		t.Fatalf("可见 stdout 超过上限：%d 字节", len(result.Stdout))
	}
	if result.TotalBytes <= int64(req.MaxOutputBytes) {
		t.Fatalf("TotalBytes 应记录真实总量：%d", result.TotalBytes)
	}
}

func TestRunKeepsOutputUnderLimitIntact(t *testing.T) {
	requireWindows(t)
	req := defaultRequest(t, "Write-Output 'short'", DefaultLimits())
	req.MaxOutputBytes = 4096
	result, err := Run(context.Background(), req)
	if err != nil {
		t.Fatalf("Run 失败：%v", err)
	}
	if result.Truncated {
		t.Fatal("未超上限时不得标记 Truncated")
	}
	if !strings.Contains(result.Stdout, "short") {
		t.Fatalf("stdout 丢失：%q", result.Stdout)
	}
}

func TestChunksSplitByPayloadLimitAndKeepOrder(t *testing.T) {
	payload := strings.Repeat("a", 2500)
	chunks := SplitOutput("cmd-1", StreamStdout, payload, 1024)
	if len(chunks) != 3 {
		t.Fatalf("期望 3 片，got %d", len(chunks))
	}
	for i, chunk := range chunks {
		if chunk.Seq != i {
			t.Fatalf("片序必须从 0 连续递增：第 %d 片 seq=%d", i, chunk.Seq)
		}
		if len(chunk.Data) > 1024 {
			t.Fatalf("第 %d 片超过载荷上限：%d", i, len(chunk.Data))
		}
		if chunk.Stream != StreamStdout {
			t.Fatalf("流标识丢失：%q", chunk.Stream)
		}
		if chunk.CommandID != "cmd-1" {
			t.Fatalf("command id 丢失：%q", chunk.CommandID)
		}
	}
	joined := strings.Join([]string{chunks[0].Data, chunks[1].Data, chunks[2].Data}, "")
	if joined != payload {
		t.Fatal("分片拼接必须还原原文")
	}
}

func TestChunksStayWithinUTF8Boundaries(t *testing.T) {
	// 中文按字节切会把 rune 切坏；输出必须按 rune 边界回退。
	payload := strings.Repeat("中", 400) // 1200 字节
	chunks := SplitOutput("cmd-2", StreamStderr, payload, 100)
	var rebuilt strings.Builder
	for _, chunk := range chunks {
		if len(chunk.Data) > 100 {
			t.Fatalf("分片超过上限：%d", len(chunk.Data))
		}
		if !utf8.ValidString(chunk.Data) {
			t.Fatalf("分片切断了 UTF-8 字符：%q", chunk.Data)
		}
		rebuilt.WriteString(chunk.Data)
	}
	if rebuilt.String() != payload {
		t.Fatal("分片拼接必须还原原文")
	}
}

func TestChunksOfEmptyPayloadProduceNothing(t *testing.T) {
	if chunks := SplitOutput("cmd-3", StreamStdout, "", 1024); len(chunks) != 0 {
		t.Fatalf("空输出不应产生分片，got %d", len(chunks))
	}
}

func TestSplitOutputRejectsNonPositiveLimit(t *testing.T) {
	if chunks := SplitOutput("cmd-4", StreamStdout, "abc", 0); chunks != nil {
		t.Fatalf("非法片长必须返回 nil，got %d 片", len(chunks))
	}
}

func TestChunksNeverSplitRuneEvenWhenLimitSmallerThanRune(t *testing.T) {
	// 片长 2 字节小于一个汉字（3 字节）：不能死循环，也不能切出坏字符。
	payload := strings.Repeat("中", 3)
	chunks := SplitOutput("cmd-5", StreamStdout, payload, 2)
	var rebuilt strings.Builder
	for _, chunk := range chunks {
		if !utf8.ValidString(chunk.Data) {
			t.Fatalf("分片切断了 UTF-8 字符：%q", chunk.Data)
		}
		rebuilt.WriteString(chunk.Data)
	}
	if rebuilt.String() != payload {
		t.Fatalf("分片拼接必须还原原文，got %q", rebuilt.String())
	}
}

func TestResultChunksSequenceIsContinuousAcrossStreams(t *testing.T) {
	result := Result{
		CommandID: "cmd-6",
		Stdout:    strings.Repeat("o", 700),
		Stderr:    strings.Repeat("e", 700),
	}
	chunks := result.Chunks(512)
	if len(chunks) != 4 {
		t.Fatalf("期望 4 片（两路各 2 片），got %d", len(chunks))
	}
	for i, chunk := range chunks {
		if chunk.Seq != i {
			t.Fatalf("seq 必须跨流连续：第 %d 片 seq=%d", i, chunk.Seq)
		}
		if chunk.CommandID != "cmd-6" {
			t.Fatalf("command id 丢失：%q", chunk.CommandID)
		}
	}
	if chunks[0].Stream != StreamStdout || chunks[1].Stream != StreamStdout {
		t.Fatal("stdout 分片必须在前")
	}
	if chunks[2].Stream != StreamStderr || chunks[3].Stream != StreamStderr {
		t.Fatal("stderr 分片必须在后")
	}
}

func TestResultChunksFallBackToProtocolLimit(t *testing.T) {
	result := Result{CommandID: "cmd-7", Stdout: "ok"}
	chunks := result.Chunks(0)
	if len(chunks) != 1 {
		t.Fatalf("期望 1 片，got %d", len(chunks))
	}
	if len(chunks[0].Data) > ChunkPayloadMaxBytes {
		t.Fatalf("回落上限应为协议常量，got %d", len(chunks[0].Data))
	}
}

func TestWaitReadersGivesUpWhenReaderNeverReturns(t *testing.T) {
	// 复现真实故障：进程树被杀，但某处仍握着管道写端，读取端永不返回；
	// 且强制关闭读端也不生效。收尾等待必须有上限，否则 daemon 被一条命令永久挂住
	//（实测出现过 4536s 未返回）。
	var readers sync.WaitGroup
	readers.Add(1) // 永不 Done

	forced := make(chan struct{})
	forceClose := func() { close(forced) }

	started := time.Now()
	waitReaders(&readers, 100*time.Millisecond, forceClose)
	elapsed := time.Since(started)

	if elapsed > 2*time.Second {
		t.Fatalf("收尾等待必须有界，实际耗时 %s", elapsed)
	}
	select {
	case <-forced:
	default:
		t.Fatal("超时后应尝试强制关闭读端")
	}
}
