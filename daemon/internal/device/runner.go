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

// WithSyncRunner 让通道把 sync.* 消息转给 runner，并在通道退出时通知它。
//
// 注意顺序：先 Attach 再开始读，先停读再 Detach。反过来会让一条正在处理
// 的分片在 Detach 之后才发 ack，而那时 sender 已经被清空。
//
// Detach 的保证：它由 Channel 的 Run 在退出时统一执行一次，覆盖正常 Stop、
// 上下文取消、不可恢复关闭与重连断开四种退出方式。只靠 OnStateChange 不够——
// Stop 与上下文取消都不会触发状态回调，runner 会一直以为自己还挂着 sender。
func (c *Channel) WithSyncRunner(runner SyncRunner) {
	if runner == nil {
		return
	}
	c.mu.Lock()
	c.syncRunner = runner
	c.mu.Unlock()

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
			c.markRunnerAttached()
			if previousState != nil {
				previousState(state, detail)
			}
			return
		}
		if previousState != nil {
			previousState(state, detail)
		}
		c.detachRunner()
	}
}

// markRunnerAttached 记录 runner 当前已 Attach，供退出路径判断是否要 Detach。
func (c *Channel) markRunnerAttached() {
	c.mu.Lock()
	c.runnerAttached = true
	c.mu.Unlock()
}

// detachRunner 在 runner 确实已 Attach 时执行一次 Detach。
//
// 幂等：重连断开与 Run 退出两条路径都可能走到这里，重复 Detach 会把
// 已经清空的 sender 再清一次，虽然无害但会掩盖真实调用次数。
func (c *Channel) detachRunner() {
	c.mu.Lock()
	runner := c.syncRunner
	attached := c.runnerAttached
	c.runnerAttached = false
	c.mu.Unlock()
	if runner != nil && attached {
		runner.Detach()
	}
}
