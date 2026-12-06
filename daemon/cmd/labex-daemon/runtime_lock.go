package main

import (
	"fmt"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/dirlock"
)

// acquireDaemonRuntimeLock 取得 daemon-wide runtime 单实例锁。
//
// run、run --tray、tray 与 desktop-service 共用这一把锁：同一 state directory
// 只允许一个常驻 runtime。锁不可用时 fail closed —— 绝不退化成「只靠目录锁」
// 或「靠 PID 文件判断」，因为旧实例可能没有绑定任何目录。
//
// pair / status / unpair 是一次性命令，不调用本函数。
func acquireDaemonRuntimeLock(stateDir string) (*dirlock.RuntimeLock, error) {
	lock, err := dirlock.AcquireRuntime(stateDir)
	if err != nil {
		return nil, fmt.Errorf("已有另一个 labex-daemon 实例在运行（同一状态目录只能有一个常驻进程）：%w", err)
	}
	return lock, nil
}
