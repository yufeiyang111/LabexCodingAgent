package device

import (
	"crypto/rand"
	"encoding/hex"
	"runtime"
)

// newMessageID 生成一条消息的唯一 id（协议 §3 信封字段）。
//
// 用随机 16 字节而不是 ULID：这个 id 只用于把响应与请求对上（ping/pong 的
// id 原样回传），不需要单调性，也不需要可排序。
func newMessageID() string {
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		// 极端情况下的兜底：宁可 id 不唯一也不能让心跳停掉。
		return "msg_fallback"
	}
	return "msg_" + hex.EncodeToString(buffer)
}

// runtimeGOOS 包一层，便于测试在非本平台上构造请求体。
func runtimeGOOS() string {
	return runtime.GOOS
}
