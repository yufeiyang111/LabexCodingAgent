//go:build windows

// 唯一职责（runner_windows.go）：在 Windows 上启动受控进程、接入 Job Object、提供等待与终止。
//
// 为什么不用 os/exec + cmd.Process.Kill：
//   - os/exec 没有把进程放进 Job Object 的入口，杀父进程后子进程仍在跑；
//   - 需要 CREATE_SUSPENDED 才能保证"先入 Job 再开跑"，否则子进程可能在入 Job 前就派生。
//
// 因此这里直接走 CreateProcess + CreatePipe，并在 ResumeThread 之前完成 AssignProcessToJobObject。
package exec

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

const platformSupported = true

type processSpec struct {
	CommandLine string
	WorkingDir  string
	Shell       ShellKind
}

type platformProcess struct {
	process windows.Handle
	thread  windows.Handle
	job     *jobObject
	stdout  *os.File
	stderr  *os.File

	waitOnce sync.Once
	waitCode int
	waitErr  error

	closeOnce sync.Once
}

func startProcess(spec processSpec) (*platformProcess, error) {
	exe, args, err := shellCommand(spec.Shell, spec.CommandLine)
	if err != nil {
		return nil, err
	}

	stdoutRead, stdoutWrite, err := createPipe()
	if err != nil {
		return nil, err
	}
	stderrRead, stderrWrite, err := createPipe()
	if err != nil {
		stdoutRead.Close()
		stdoutWrite.Close()
		return nil, err
	}

	job, err := newJobObject()
	if err != nil {
		closeAll(stdoutRead, stdoutWrite, stderrRead, stderrWrite)
		return nil, err
	}

	proc, err := createSuspendedProcess(exe, args, spec.WorkingDir, stdoutWrite, stderrWrite)
	closeAll(stdoutWrite, stderrWrite)
	if err != nil {
		job.Close()
		closeAll(stdoutRead, stderrRead)
		return nil, err
	}

	if err := job.Assign(proc.Process); err != nil {
		windows.TerminateProcess(proc.Process, 1)
		windows.CloseHandle(proc.Thread)
		windows.CloseHandle(proc.Process)
		job.Close()
		closeAll(stdoutRead, stderrRead)
		return nil, err
	}
	if _, err := windows.ResumeThread(proc.Thread); err != nil {
		job.Terminate()
		windows.CloseHandle(proc.Thread)
		windows.CloseHandle(proc.Process)
		job.Close()
		closeAll(stdoutRead, stderrRead)
		return nil, fmt.Errorf("ResumeThread: %w", err)
	}
	windows.CloseHandle(proc.Thread)

	return &platformProcess{
		process: proc.Process,
		job:     job,
		stdout:  stdoutRead,
		stderr:  stderrRead,
	}, nil
}

// createSuspendedProcess 以 CREATE_SUSPENDED 启动进程，使其在进入 Job 之前不执行任何用户代码。
func createSuspendedProcess(exe string, args []string, workingDir string, stdout, stderr *os.File) (*windows.ProcessInformation, error) {
	appName, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return nil, err
	}
	commandLine, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{exe}, args...)))
	if err != nil {
		return nil, err
	}
	var currentDir *uint16
	if strings.TrimSpace(workingDir) != "" {
		currentDir, err = windows.UTF16PtrFromString(workingDir)
		if err != nil {
			return nil, err
		}
	}

	startup := windows.StartupInfo{}
	// Cb 必须设置，否则 CreateProcess 在部分 Windows 版本上会拒绝结构体。
	startup.Cb = uint32(unsafe.Sizeof(startup))
	startup.Flags = windows.STARTF_USESTDHANDLES
	startup.StdInput = windows.InvalidHandle
	startup.StdOutput = windows.Handle(stdout.Fd())
	startup.StdErr = windows.Handle(stderr.Fd())

	var info windows.ProcessInformation
	flags := uint32(windows.CREATE_SUSPENDED | windows.CREATE_NO_WINDOW)
	if err := windows.CreateProcess(
		appName, commandLine, nil, nil, true, flags, nil, currentDir, &startup, &info,
	); err != nil {
		return nil, fmt.Errorf("CreateProcess(%s): %w", exe, err)
	}
	return &info, nil
}

// createPipe 建一对匿名管道，读端不可继承（否则子进程会自己持有读端，永远等不到 EOF）。
func createPipe() (*os.File, *os.File, error) {
	var read, write windows.Handle
	sa := windows.SecurityAttributes{
		Length:        uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		InheritHandle: 1,
	}
	if err := windows.CreatePipe(&read, &write, &sa, 0); err != nil {
		return nil, nil, fmt.Errorf("CreatePipe: %w", err)
	}
	if err := windows.SetHandleInformation(read, windows.HANDLE_FLAG_INHERIT, 0); err != nil {
		windows.CloseHandle(read)
		windows.CloseHandle(write)
		return nil, nil, fmt.Errorf("SetHandleInformation: %w", err)
	}
	return os.NewFile(uintptr(read), "stdout"), os.NewFile(uintptr(write), "stdout-w"), nil
}

// 单个 shell 的参数拼装；都是常量列表，不是可调参数。
var (
	powerShellPath = `powershell.exe`
	cmdPath        = `cmd.exe`
)

// shellCommand 解析解释器可执行文件并返回其参数。
//
// CreateProcess 在指定 lpApplicationName 时**不搜索 PATH**，只按文件名会直接
// ERROR_FILE_NOT_FOUND。所以这里显式用 exec.LookPath 解析成绝对路径。
func shellCommand(shell ShellKind, commandLine string) (string, []string, error) {
	name, args := "", []string(nil)
	switch shell {
	case ShellCmd:
		name = cmdPath
		args = []string{"/d", "/s", "/c", commandLine}
	case ShellPowerShell, "":
		name = powerShellPath
		args = []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-Command", commandLine}
	default:
		return "", nil, fmt.Errorf("%w：未知 shell %q", ErrInvalidRequest, shell)
	}
	resolved, err := exec.LookPath(name)
	if err != nil {
		return "", nil, fmt.Errorf("找不到命令解释器 %s：%w", name, err)
	}
	return resolved, args, nil
}

func (p *platformProcess) Stdout() io.Reader { return p.stdout }

func (p *platformProcess) Stderr() io.Reader { return p.stderr }

// Wait 等待进程退出并返回退出码。可重复调用，结果缓存。
func (p *platformProcess) Wait() (int, error) {
	p.waitOnce.Do(func() {
		_, err := windows.WaitForSingleObject(p.process, windows.INFINITE)
		if err != nil {
			p.waitErr = fmt.Errorf("WaitForSingleObject: %w", err)
			return
		}
		var code uint32
		if err := windows.GetExitCodeProcess(p.process, &code); err != nil {
			p.waitErr = fmt.Errorf("GetExitCodeProcess: %w", err)
			return
		}
		p.waitCode = int(code)
	})
	return p.waitCode, p.waitErr
}

// Terminate 终止整棵进程树。先逐个 TerminateJobObject 再关 Job 是刻意的：
// 前者立即生效，后者保证即使前者失败也不会留下活着的子进程（KILL_ON_JOB_CLOSE）。
func (p *platformProcess) Terminate() {
	if p.job != nil {
		_ = p.job.Terminate()
	}
	if p.process != 0 {
		_ = windows.TerminateProcess(p.process, 1)
	}
}

// CloseStreams 关闭两路管道读端，让阻塞在 Read 上的采集协程退出。
// 只在等待采集超宽限期时调用，正常路径由 Close 统一释放。
func (p *platformProcess) CloseStreams() {
	if p.stdout != nil {
		_ = p.stdout.Close()
	}
	if p.stderr != nil {
		_ = p.stderr.Close()
	}
}

// Close 释放全部内核句柄。
func (p *platformProcess) Close() {
	p.closeOnce.Do(func() {
		if p.job != nil {
			_ = p.job.Close()
		}
		if p.process != 0 {
			_ = windows.CloseHandle(p.process)
			p.process = 0
		}
		p.CloseStreams()
	})
}

// processAlive 报告 PID 对应的进程是否仍存在，供测试验证进程树确实被清理。
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(handle)
	var code uint32
	if err := windows.GetExitCodeProcess(handle, &code); err != nil {
		return false
	}
	const stillActive = 259
	return code == stillActive
}

func closeAll(files ...*os.File) {
	for _, file := range files {
		if file != nil {
			_ = file.Close()
		}
	}
}
