//go:build !windows

// 唯一职责（platform_unsupported_test.go）：在未支持平台上提供与 Windows 测试同名的桩，保证测试可编译。
package exec

import "testing"

func parseChildPID(t *testing.T, stdout string) int {
	t.Helper()
	return 0
}
