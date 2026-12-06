//go:build windows

// 唯一职责（platform_windows_test.go）：为测试提供子进程 PID 解析与存活判定，不参与生产路径。
package exec

import (
	"bufio"
	"strconv"
	"strings"
)

// parseChildPID 从测试脚本的 stdout 里取出 "CHILD=<pid>" 标记。
func parseChildPID(t interface{ Fatalf(string, ...any) }, stdout string) int {
	scanner := bufio.NewScanner(strings.NewReader(stdout))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "CHILD=") {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimPrefix(line, "CHILD="))
		if err != nil {
			t.Fatalf("子进程 PID 解析失败：%q", line)
		}
		return pid
	}
	return 0
}
