// runner.go 把设备连接与同步客户端接起来。
//
// 两者的关系只有两处：连接收到 sync.* 消息时转给客户端，客户端要发消息时
// 用连接当 Sender。除此之外它们互不相识——这也是它们能被分开测试的原因。
package device

import (
	"encoding/json"
	"log"
)

// SyncRunner 是一个"能处理同步消息、并能被通知连接上下线"的组件。
//
// 用接口而不是直接依赖 sync 包：device 包已经知道"消息类型"这一层，
// 若再依赖 sync 包，两个包会互相引用（sync.Client 构造时要 device 的 Sender）。
type SyncRunner interface {
	// Attach 在连接就绪后调用，参数是可用于发消息的连接。
	Attach(sender SyncSender)
	// Detach 在连接断开时调用，用于丢弃在途分片。
	Detach()
	// Handle 处理一条 sync.* 消息。
	Handle(messageType string, payload json.RawMessage) error
}

// SyncSender 是 SyncRunner 需要的发送能力。
type SyncSender interface {
	Send(messageType string, payload any) error
}

// WithSyncRunner 让通道把 sync.* 消息转给 runner，并在连接状态变化时通知它。
//
// 注意顺序：先 Attach 再开始读，先停读再 Detach。反过来会让一条正在处理
// 的分片在 Detach 之后才发 ack，而那时 sender 已经被清空。
func (c *Channel) WithSyncRunner(runner SyncRunner) {
	if runner == nil {
		return
	}
	previous := c.config.OnMessage
	c.config.OnMessage = func(messageType string, payload json.RawMessage) {
		if previous != nil {
			previous(messageType, payload)
		}
		if err := runner.Handle(messageType, payload); err != nil {
			log.Printf("[sync] %s 处理失败：%v", messageType, err)
		}
	}
	previousState := c.config.OnStateChange
	c.config.OnStateChange = func(state, detail string) {
		if state == StateConnected {
			// 先 Attach 再触发连接回调，确保回调里启动的同步请求可见可用的 sender。
			runner.Attach(c)
			if previousState != nil {
				previousState(state, detail)
			}
			return
		}
		if previousState != nil {
			previousState(state, detail)
		}
		runner.Detach()
	}
}
