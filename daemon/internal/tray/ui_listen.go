// 唯一职责：为本机 UI 服务选监听地址——优先固定端口，占用则退回随机端口。
//
// 固定端口的唯一理由是页面 Origin 稳定：localStorage 按 origin 隔离，端口每次
// 随机的话主题、侧栏宽度、上次打开的标签与光标下次全读不到。
// 端口被占用时（另一个 daemon 实例、用户自己的程序）不报错，退回随机端口——
// 界面的可用性优先于偏好持久化，代价是这一次会话的偏好读不回来。
package tray

import (
	"fmt"
	"net"
)

func listenUISocket(preferredPort int) (net.Listener, error) {
	if preferredPort <= 0 || preferredPort > 65535 {
		return net.Listen("tcp", "127.0.0.1:0")
	}
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", preferredPort))
	if err == nil {
		return listener, nil
	}
	return net.Listen("tcp", "127.0.0.1:0")
}
