package transport

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// rangeServer 是一个支持 Range、可以按需"在传输中途断线"的测试服务端。
//
// 断线用显式声明 Content-Length 再少写一部分字节来表达：客户端会收到
// unexpected EOF，而已经收到的字节留在临时文件里——这正是真实断网的样子。
type rangeServer struct {
	payload    []byte
	hash       string
	breakOnce  bool
	breakAfter int64
	statusCode int
	requireSig string

	mu       sync.Mutex
	requests []string
	devices  []string
	broke    bool
}

func newRangeServer(t *testing.T, payload []byte) (*rangeServer, *httptest.Server) {
	t.Helper()
	sum := sha256.Sum256(payload)
	server := &rangeServer{payload: payload, hash: hex.EncodeToString(sum[:])}
	httpServer := httptest.NewServer(http.HandlerFunc(server.handle))
	t.Cleanup(httpServer.Close)
	return server, httpServer
}

func (s *rangeServer) handle(writer http.ResponseWriter, request *http.Request) {
	s.mu.Lock()
	s.requests = append(s.requests, request.Header.Get("Range"))
	s.devices = append(s.devices, request.Header.Get("X-Labex-Device-Id"))
	shouldBreak := s.breakOnce && !s.broke
	if shouldBreak {
		s.broke = true
	}
	s.mu.Unlock()

	if s.requireSig != "" && request.URL.Query().Get("sig") != s.requireSig {
		writer.WriteHeader(http.StatusForbidden)
		return
	}
	if s.statusCode != 0 {
		writer.WriteHeader(s.statusCode)
		return
	}

	start := int64(0)
	status := http.StatusOK
	if header := request.Header.Get("Range"); header != "" {
		parsed, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(header, "bytes="), "-"), 10, 64)
		if err != nil || parsed >= int64(len(s.payload)) {
			writer.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		start = parsed
		status = http.StatusPartialContent
		writer.Header().Set("Content-Range",
			fmt.Sprintf("bytes %d-%d/%d", start, len(s.payload)-1, len(s.payload)))
	}
	body := s.payload[start:]
	writer.Header().Set("Content-Length", strconv.Itoa(len(body)))
	writer.WriteHeader(status)

	if !shouldBreak {
		_, _ = writer.Write(body)
		return
	}
	// 故意只写一部分然后掐断连接。
	cut := s.breakAfter
	if cut <= 0 || cut > int64(len(body)) {
		cut = int64(len(body)) / 2
	}
	_, _ = writer.Write(body[:cut])
	if flusher, ok := writer.(http.Flusher); ok {
		flusher.Flush()
	}
	panic(http.ErrAbortHandler)
}

func (s *rangeServer) requestCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.requests)
}

func (s *rangeServer) rangeHeaders() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.requests...)
}

func (s *rangeServer) deviceHeaders() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.devices...)
}

const testDeviceID = "test-device-001"

func ticketFor(server *httptest.Server, hash string, size int64) DownloadTicket {
	return DownloadTicket{
		URL:         server.URL + "/sync/download/pkg1",
		ExpiresAt:   "2026-11-24T15:00:00",
		PackageHash: hash,
		SizeBytes:   size,
	}
}

func payloadOf(size int) []byte {
	payload := make([]byte, size)
	for i := range payload {
		payload[i] = byte((i*7 + 13) % 251)
	}
	return payload
}

func TestFetchDownloadsWholePackage(t *testing.T) {
	payload := payloadOf(300 * 1024)
	server, httpServer := newRangeServer(t, payload)
	dest := filepath.Join(t.TempDir(), "pkg.bin")

	result, err := (&Downloader{DeviceID: testDeviceID}).Fetch(context.Background(),
		ticketFor(httpServer, server.hash, int64(len(payload))), dest)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if result.Bytes != int64(len(payload)) {
		t.Fatalf("Bytes = %d, want %d", result.Bytes, len(payload))
	}
	if result.Resumed {
		t.Fatal("fresh download must not report Resumed")
	}
	content, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("read dest: %v", err)
	}
	if string(content) != string(payload) {
		t.Fatal("downloaded content differs from source")
	}
}

// AC-T-02b 的核心：断线后必须从已有字节继续，而不是从头重下。
func TestFetchResumesAfterInterruption(t *testing.T) {
	payload := payloadOf(600 * 1024)
	server, httpServer := newRangeServer(t, payload)
	server.breakOnce = true
	server.breakAfter = 200 * 1024
	dest := filepath.Join(t.TempDir(), "pkg.bin")

	result, err := (&Downloader{DeviceID: testDeviceID}).Fetch(context.Background(),
		ticketFor(httpServer, server.hash, int64(len(payload))), dest)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if !result.Resumed {
		t.Fatal("second attempt must report Resumed")
	}
	if result.Attempts < 2 {
		t.Fatalf("Attempts = %d, want >= 2", result.Attempts)
	}
	headers := server.rangeHeaders()
	if len(headers) < 2 || headers[1] == "" {
		t.Fatalf("second request must carry a Range header, got %q", headers)
	}
	if headers[1] == "bytes=0-" {
		t.Fatalf("resume started from 0 instead of the partial offset: %q", headers[1])
	}
	content, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("read dest: %v", err)
	}
	sum := sha256.Sum256(content)
	if hex.EncodeToString(sum[:]) != server.hash {
		t.Fatal("resumed file hash differs from package hash")
	}
}

// 票据过期（401/403）重试原 URL 一定还是同样结果，必须立刻失败让调用方重新申请。
func TestFetchDoesNotRetryRejectedTicket(t *testing.T) {
	payload := payloadOf(64 * 1024)
	server, httpServer := newRangeServer(t, payload)
	server.statusCode = http.StatusForbidden
	dest := filepath.Join(t.TempDir(), "pkg.bin")

	_, err := (&Downloader{DeviceID: testDeviceID}).Fetch(context.Background(),
		ticketFor(httpServer, server.hash, int64(len(payload))), dest)
	if !errors.Is(err, ErrTicketRejected) {
		t.Fatalf("want ErrTicketRejected, got %v", err)
	}
	if count := server.requestCount(); count != 1 {
		t.Fatalf("rejected ticket was retried %d times", count)
	}
}

// 416 表示本地已下载的内容与服务端的包对不上，只能丢掉重来。
func TestFetchRestartsFromZeroOnRangeNotSatisfiable(t *testing.T) {
	payload := payloadOf(200 * 1024)
	server, httpServer := newRangeServer(t, payload)
	dest := filepath.Join(t.TempDir(), "pkg.bin")
	// 造一个"比包还长"的残留文件：真实成因是上一次下载写进了别的包。
	if err := os.WriteFile(dest, append(append([]byte(nil), payload...), []byte("stale")...), 0o644); err != nil {
		t.Fatalf("seed partial: %v", err)
	}

	result, err := (&Downloader{DeviceID: testDeviceID}).Fetch(context.Background(),
		ticketFor(httpServer, server.hash, int64(len(payload))), dest)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if result.Resumed {
		t.Fatal("oversized partial must be discarded, not resumed")
	}
	content, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("read dest: %v", err)
	}
	if string(content) != string(payload) {
		t.Fatal("content after restart differs from package")
	}
}

// 哈希不符必须整包重下；连续不符则以 ErrPackageHashMismatch 显式失败。
func TestFetchFailsAfterRepeatedHashMismatch(t *testing.T) {
	payload := payloadOf(64 * 1024)
	server, httpServer := newRangeServer(t, payload)
	dest := filepath.Join(t.TempDir(), "pkg.bin")

	_, err := (&Downloader{DeviceID: testDeviceID, MaxHashAttempts: 2}).Fetch(context.Background(),
		ticketFor(httpServer, strings.Repeat("0", 64), int64(len(payload))), dest)
	if !errors.Is(err, ErrPackageHashMismatch) {
		t.Fatalf("want ErrPackageHashMismatch, got %v", err)
	}
	if count := server.requestCount(); count != 2 {
		t.Fatalf("want 2 hash rounds, got %d requests", count)
	}
}

// 服务端从错误的位置续传会把两段内容拼成"长度对、内容错"的文件。
// 这类错误只能在整包哈希处暴露，代价是整包重下，所以必须在源头拦住。
func TestFetchRejectsMismatchedContentRange(t *testing.T) {
	payload := payloadOf(200 * 1024)
	sum := sha256.Sum256(payload)
	handler := http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(payload)-1, len(payload)))
		writer.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		writer.WriteHeader(http.StatusPartialContent)
		_, _ = writer.Write(payload)
	})
	httpServer := httptest.NewServer(handler)
	defer httpServer.Close()

	dest := filepath.Join(t.TempDir(), "pkg.bin")
	// 预置 8 KiB 残留，使请求带上 Range: bytes=8192-
	if err := os.WriteFile(dest, payload[:8192], 0o644); err != nil {
		t.Fatalf("seed partial: %v", err)
	}
	_, err := (&Downloader{DeviceID: testDeviceID, MaxAttempts: 1}).Fetch(context.Background(),
		ticketFor(httpServer, hex.EncodeToString(sum[:]), int64(len(payload))), dest)
	if !errors.Is(err, ErrDownloadIncomplete) {
		t.Fatalf("want ErrDownloadIncomplete, got %v", err)
	}
}

// 服务端忽略 Range 直接回 200 时，只能整体重写；否则文件会被追加成两倍长。
func TestFetchRewritesWhenServerIgnoresRange(t *testing.T) {
	payload := payloadOf(50 * 1024)
	sum := sha256.Sum256(payload)
	handler := http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		writer.WriteHeader(http.StatusOK)
		_, _ = writer.Write(payload)
	})
	httpServer := httptest.NewServer(handler)
	defer httpServer.Close()

	dest := filepath.Join(t.TempDir(), "pkg.bin")
	if err := os.WriteFile(dest, []byte("stale-bytes"), 0o644); err != nil {
		t.Fatalf("seed partial: %v", err)
	}
	result, err := (&Downloader{DeviceID: testDeviceID}).Fetch(context.Background(),
		ticketFor(httpServer, hex.EncodeToString(sum[:]), int64(len(payload))), dest)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if result.Bytes != int64(len(payload)) {
		t.Fatalf("Bytes = %d, want %d", result.Bytes, len(payload))
	}
}

func TestFetchReportsProgress(t *testing.T) {
	payload := payloadOf(300 * 1024)
	server, httpServer := newRangeServer(t, payload)
	dest := filepath.Join(t.TempDir(), "pkg.bin")
	var seen []int64
	downloader := &Downloader{DeviceID: testDeviceID, Progress: func(written int64) { seen = append(seen, written) }}

	if _, err := downloader.Fetch(context.Background(),
		ticketFor(httpServer, server.hash, int64(len(payload))), dest); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(seen) == 0 {
		t.Fatal("progress was never reported")
	}
	if final := seen[len(seen)-1]; final != int64(len(payload)) {
		t.Fatalf("last progress = %d, want %d", final, len(payload))
	}
}
