//go:build windows

// 唯一职责（jobobject_windows.go）：创建并配置 Job Object，把进程树收拢到一个可整体终止的内核对象。
package exec

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// jobObject 持有 Windows Job Object 句柄。
//
// JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE 是这里的关键：无论我们是正常结束、超时击杀，
// 还是 daemon 自己崩掉导致句柄被内核回收，整棵进程树都会被一起终止。
// 仅靠 TerminateProcess(父进程) 在 Windows 上杀不掉已经在跑的子进程。
type jobObject struct {
	handle windows.Handle
}

func newJobObject() (*jobObject, error) {
	handle, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, fmt.Errorf("CreateJobObject: %w", err)
	}
	job := &jobObject{handle: handle}
	if err := job.setKillOnClose(); err != nil {
		_ = job.Close()
		return nil, err
	}
	return job, nil
}

func (j *jobObject) setKillOnClose() error {
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(
		j.handle,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		return fmt.Errorf("SetInformationJobObject(KILL_ON_JOB_CLOSE): %w", err)
	}
	return nil
}

// Assign 把进程加入 Job。加入后该进程派生的所有子进程默认同属这个 Job。
func (j *jobObject) Assign(process windows.Handle) error {
	if err := windows.AssignProcessToJobObject(j.handle, process); err != nil {
		return fmt.Errorf("AssignProcessToJobObject: %w", err)
	}
	return nil
}

// Terminate 终止 Job 内的全部进程。
func (j *jobObject) Terminate() error {
	if j == nil || j.handle == 0 {
		return nil
	}
	return windows.TerminateJobObject(j.handle, 1)
}

// Close 释放句柄。配合 KILL_ON_JOB_CLOSE，这一步本身就会终止残余进程。
func (j *jobObject) Close() error {
	if j == nil || j.handle == 0 {
		return nil
	}
	err := windows.CloseHandle(j.handle)
	j.handle = 0
	return err
}
