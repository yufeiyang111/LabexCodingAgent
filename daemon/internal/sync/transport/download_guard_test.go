package transport

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

// 这一组覆盖"票据与设备的约束"以及"解析边角"：
// 票据字段缺失、设备头缺失、重复投递、Content-Range 形状。
//
// 与 download_test.go 分开：那里测的是"能不能把包完整拿下来"（下载状态机），
// 这里测的是"拿之前和拿之后各自的边界"（鉴权与解析）。合成一个文件会让
// 两组断言杂在一起，失败时看不出坏的是下载逻辑还是入参校验。
func TestFetchRejectsIncompleteTicket(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "pkg.bin")
	for _, ticket := range []DownloadTicket{
		{PackageHash: "abc", SizeBytes: 1},
		{URL: "http://x/y", SizeBytes: 1},
	} {
		if _, err := (&Downloader{DeviceID: testDeviceID}).Fetch(context.Background(), ticket, dest); err == nil {
			t.Fatalf("accepted incomplete ticket %+v", ticket)
		}
	}
}

// 票据绑定设备，所以设备头不是可选的。漏发会让每次请求都被判 DEVICE_MISMATCH
// 并返回 401——这个失败看起来像"票据过期"，排障时会先去查票据。
// 这里把它固定成构造期的显式失败，而不是等一次真实下载才暴露。
func TestFetchRequiresDeviceID(t *testing.T) {
	payload := payloadOf(1024)
	server, httpServer := newRangeServer(t, payload)
	dest := filepath.Join(t.TempDir(), "pkg.bin")

	_, err := (&Downloader{}).Fetch(context.Background(),
		ticketFor(httpServer, server.hash, int64(len(payload))), dest)
	if err == nil {
		t.Fatal("downloader without DeviceID must fail before issuing any request")
	}
	if count := server.requestCount(); count != 0 {
		t.Fatalf("no request should be made without a device id, got %d", count)
	}
}

// 设备头必须逐请求携带：续传是新的一次请求，漏发会被服务端判成换设备。
func TestFetchSendsDeviceHeaderOnEveryAttempt(t *testing.T) {
	payload := payloadOf(400 * 1024)
	server, httpServer := newRangeServer(t, payload)
	server.breakOnce = true
	server.breakAfter = 100 * 1024
	dest := filepath.Join(t.TempDir(), "pkg.bin")

	if _, err := (&Downloader{DeviceID: "device-x"}).Fetch(context.Background(),
		ticketFor(httpServer, server.hash, int64(len(payload))), dest); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	headers := server.deviceHeaders()
	if len(headers) < 2 {
		t.Fatalf("expected at least 2 requests (interrupted + resume), got %d", len(headers))
	}
	for index, header := range headers {
		if header != "device-x" {
			t.Fatalf("request %d sent device header %q", index, header)
		}
	}
}

func TestFetchHonoursContextCancellation(t *testing.T) {
	payload := payloadOf(512 * 1024)
	server, httpServer := newRangeServer(t, payload)
	server.breakOnce = true
	server.breakAfter = 1024
	dest := filepath.Join(t.TempDir(), "pkg.bin")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := (&Downloader{DeviceID: testDeviceID}).Fetch(ctx, ticketFor(httpServer, server.hash, int64(len(payload))), dest)
	if err == nil {
		t.Fatal("cancelled context must fail")
	}
	if !errors.Is(err, context.Canceled) && !errors.Is(err, ErrDownloadIncomplete) {
		t.Fatalf("unexpected error %v", err)
	}
}

func TestParseDownloadTicket(t *testing.T) {
	// 字段名必须是 camelCase：票据由后端 Java record 序列化，协议 §4.5 的示例
	// 也是 camelCase。用 snake_case 时三个字段全会解出零值，而"url 缺失"
	// 会先报错——看起来像票据格式坏了，实际是字段名不匹配。
	valid := `{"url":"https://h/api/sync/download/x?sig=s","expiresAt":"2026-11-24T15:00:00Z","packageHash":"abc","sizeBytes":1024}`
	ticket, err := ParseDownloadTicket([]byte(valid))
	if err != nil {
		t.Fatalf("ParseDownloadTicket: %v", err)
	}
	if ticket.SizeBytes != 1024 || ticket.PackageHash != "abc" {
		t.Fatalf("unexpected ticket %+v", ticket)
	}

	cases := map[string]string{
		"missing url":       `{"packageHash":"abc","sizeBytes":1}`,
		"missing hash":      `{"url":"https://h/x","sizeBytes":1}`,
		"non-positive size": `{"url":"https://h/x","packageHash":"abc","sizeBytes":0}`,
		"not json":          `not-json`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseDownloadTicket([]byte(body)); err == nil {
				t.Fatalf("accepted invalid ticket body %s", body)
			}
		})
	}
}

func TestContentRangeStartParsing(t *testing.T) {
	cases := []struct {
		header string
		want   int64
		ok     bool
	}{
		{"bytes 0-1023/4096", 0, true},
		{"bytes 2048-4095/4096", 2048, true},
		{"bytes 1024-2047/*", 1024, true},
		{"", 0, false},
		{"items 0-1/2", 0, false},
		{"bytes 0-1", 0, false},
		{"bytes a-b/c", 0, false},
	}
	for _, testCase := range cases {
		start, err := contentRangeStart(testCase.header)
		if testCase.ok && err != nil {
			t.Fatalf("%q: unexpected error %v", testCase.header, err)
		}
		if !testCase.ok && err == nil {
			t.Fatalf("%q: expected error", testCase.header)
		}
		if testCase.ok && start != testCase.want {
			t.Fatalf("%q: start = %d, want %d", testCase.header, start, testCase.want)
		}
	}
}
