package tray

import (
	"net"
	"strconv"
	"testing"
)

// freePort 拿一个「刚刚还空闲」的端口号：先监听再关掉。
func freePort(t *testing.T) int {
	t.Helper()
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("probe listen: %v", err)
	}
	port := probe.Addr().(*net.TCPAddr).Port
	if err := probe.Close(); err != nil {
		t.Fatalf("probe close: %v", err)
	}
	return port
}

// TestListenUISocketPrefersPortAndFallsBack 固定端口可用时用它，被占用时退回随机端口。
//
// 退回不是防御性代码：托盘入口与 desktop-service 入口都会起这个服务，
// 用户自己的程序也可能占着端口。占不到时界面必须照样能用。
func TestListenUISocketPrefersPortAndFallsBack(t *testing.T) {
	port := freePort(t)

	listener, err := listenUISocket(port)
	if err != nil {
		t.Fatalf("固定端口可用时必须用它：%v", err)
	}
	defer listener.Close()
	if got := listener.Addr().(*net.TCPAddr).Port; got != port {
		t.Fatalf("应当监听 %d，实际 %d", port, got)
	}

	second, err := listenUISocket(port)
	if err != nil {
		t.Fatalf("端口被占用时必须退回随机端口，实际报错：%v", err)
	}
	defer second.Close()
	if second.Addr().(*net.TCPAddr).Port == port {
		t.Fatalf("端口已被占用，不得复用 %d", port)
	}
}

func TestListenUISocketZeroPortIsRandom(t *testing.T) {
	listener, err := listenUISocket(0)
	if err != nil {
		t.Fatalf("0 表示随机端口：%v", err)
	}
	defer listener.Close()
	if listener.Addr().(*net.TCPAddr).Port == 0 {
		t.Fatalf("随机端口不得为 0")
	}
}

// TestStartUIServerHonorsFixedPort 端到端确认固定端口真的落到 URL 上。
func TestStartUIServerHonorsFixedPort(t *testing.T) {
	port := freePort(t)
	srv := startStatsUIServer(t, unpairedHub(), UIServerOptions{Port: port})

	want := "http://127.0.0.1:" + strconv.Itoa(port) + "/"
	if srv.URL() != want {
		t.Fatalf("URL 必须是 %q，实际 %q", want, srv.URL())
	}
}
