package desktop

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
)

// MaxHostFrameBytes 限制 service ↔ UI host 控制管道单个长度前缀帧的大小。
const MaxHostFrameBytes = MaxFrameBytes

// HostMessageType 标识 owner 与 UI host 子进程间控制帧的消息类型。
type HostMessageType string

const (
	HostCommandBootstrap HostMessageType = "bootstrap"
	HostCommandActivate  HostMessageType = "activate"
	HostCommandShutdown  HostMessageType = "shutdown"

	HostEventReady HostMessageType = "ready"
	HostEventError HostMessageType = "host_error"
)

// HostMessage 表示经由 stdin/stdout 管道传递的控制消息。
// Bootstrap Token 只允许出现在此内存与管道结构体中，不得写入 argv、env、URL 或日志。
type HostMessage struct {
	Type    HostMessageType `json:"type"`
	Origin  string          `json:"origin,omitempty"`
	URL     string          `json:"url,omitempty"`
	Token   string          `json:"token,omitempty"`
	Code    string          `json:"code,omitempty"`
	Message string          `json:"message,omitempty"`
}

// WriteHostFrame 按 4 字节大端长度前缀将 HostMessage 写入控制管道。
func WriteHostFrame(w io.Writer, msg HostMessage) error {
	payload, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	if len(payload) == 0 || len(payload) > MaxHostFrameBytes {
		return errors.New("UI host frame exceeds size limit")
	}
	var header [frameHeaderBytes]byte
	binary.BigEndian.PutUint32(header[:], uint32(len(payload)))
	if _, err := w.Write(header[:]); err != nil {
		return err
	}
	_, err = w.Write(payload)
	return err
}

// ReadHostFrame 从控制管道读取单条 HostMessage，先校验帧头大小再分配负载缓冲。
func ReadHostFrame(r io.Reader) (HostMessage, error) {
	var header [frameHeaderBytes]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return HostMessage{}, err
	}
	size := binary.BigEndian.Uint32(header[:])
	if size == 0 || size > MaxHostFrameBytes {
		return HostMessage{}, errors.New("UI host frame exceeds size limit")
	}
	payload := make([]byte, size)
	if _, err := io.ReadFull(r, payload); err != nil {
		return HostMessage{}, err
	}
	var msg HostMessage
	if err := json.Unmarshal(payload, &msg); err != nil {
		return HostMessage{}, err
	}
	return msg, nil
}
