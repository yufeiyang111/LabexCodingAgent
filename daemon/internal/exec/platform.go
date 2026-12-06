// 唯一职责（platform.go）：给出平台支持的判定入口，平台实现文件不互相依赖。
package exec

import "runtime"

// PlatformOS 是编译目标平台。测试用它断言"支持声明"与平台一致，
// 避免 Linux 交叉编译通过被误读成该平台执行已可用。
const PlatformOS = runtime.GOOS

// Supported 报告当前平台是否具备受支持的本机命令执行实现。
//
// 调用方（含未来的 cmd.request 派发层）必须据此决定是否声明 exec 能力；
// 不能用"能编译"替代"该平台的执行语义已验收"。
func Supported() bool {
	return platformSupported && PlatformOS == "windows"
}
