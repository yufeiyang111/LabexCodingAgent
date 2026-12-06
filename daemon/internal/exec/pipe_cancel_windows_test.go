//go:build windows

// 唯一职责（pipe_cancel_windows_test.go）：固定"关闭读端必须能让阻塞中的采集协程退出"这一语义。
//
// 为什么单独测：Windows 上对同步管道句柄调用 CloseHandle 并不取消另一个线程里
// 正在进行的 ReadFile。若采集协程卡在那里，Run 的收尾等待就会没有上限，
// daemon 会被一条命令永久挂住。这里用真实管道复现该场景。
package exec

import (
	"io"
	"testing"
	"time"
)

func TestCloseStreamsUnblocksBlockedReader(t *testing.T) {
	reader, writer, err := createPipe()
	if err != nil {
		t.Fatalf("createPipe: %v", err)
	}
	defer writer.Close()

	proc := &platformProcess{stdout: reader, stderr: nil}
	collected := newCollector(1024, 1<<20)

	done := make(chan struct{})
	go func() {
		defer close(done)
		collected.drain(StreamStdout, io.Reader(reader))
	}()

	// 等读取端真正阻塞在 Read 上：没有写端数据时它不会返回。
	time.Sleep(100 * time.Millisecond)

	proc.CloseStreams()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("CloseStreams 未能解除阻塞中的读取：采集协程会永久卡住")
	}
}
