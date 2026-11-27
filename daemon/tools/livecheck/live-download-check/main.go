// live-check 用真实后端验证 daemon 的 HTTP 数据面：完整下载 + 中断续传。
//
// 与 download_test.go 的区别：那里的服务端是 httptest 替身，本程序打的是
// 真实 Spring Boot 实例，走真实票据、真实 206、真实 Content-Range。
// 这一步不能由单元测试代替——票据绑定、代理头、响应头形状都只在真服务上成立。
//
// 用法：
//
//	go run ./tools/livecheck/live-download-check -url=<签名URL> -hash=<packageHash> -size=<bytes> [-device=<id>]
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	daemonsync "github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/transport"
)

func main() {
	url := flag.String("url", "", "signed download URL")
	hash := flag.String("hash", "", "expected package SHA-256")
	size := flag.Int64("size", 0, "expected package bytes")
	device := flag.String("device", "bench-go-device", "device id header")
	flag.Parse()
	if *url == "" || *hash == "" || *size <= 0 {
		fail("url, hash and size are required")
	}

	dir, err := os.MkdirTemp("", "labex-live-download-")
	if err != nil {
		fail(err.Error())
	}
	defer os.RemoveAll(dir)
	dest := filepath.Join(dir, "pkg.json")

	// 第一轮：故意只预置前半段，验证续传而不是从头下载。
	half := *size / 2
	if err := seedPartial(*url, *device, dest, half); err != nil {
		fail("seed partial: " + err.Error())
	}
	fmt.Printf("预置部分内容 %d / %d 字节（模拟上次中断）\n", half, *size)

	downloader := &daemonsync.Downloader{
		Client:   &http.Client{Timeout: 5 * time.Minute},
		DeviceID: *device,
		Progress: func(written int64) {
			// 只在过半时打一次，避免刷屏
			if written >= *size && written-*size < 4*1024*1024 {
				fmt.Printf("进度 %d / %d 字节\n", written, *size)
			}
		},
	}
	ticket := daemonsync.DownloadTicket{
		URL:         *url,
		PackageHash: *hash,
		SizeBytes:   *size,
	}
	start := time.Now()
	result, err := downloader.Fetch(context.Background(), ticket, dest)
	elapsed := time.Since(start)
	if err != nil {
		fail(err.Error())
	}

	actual, err := fileHashOf(dest)
	if err != nil {
		fail(err.Error())
	}
	fmt.Printf("结果：%d 字节，续传=%v，HTTP 请求 %d 次，哈希校验 %d 轮，耗时 %.2f s（%.1f MiB/s）\n",
		result.Bytes, result.Resumed, result.Attempts, result.HashAttempts,
		elapsed.Seconds(), float64(result.Bytes)/1024/1024/elapsed.Seconds())
	fmt.Printf("哈希一致：%v\n", actual == *hash)
	if actual != *hash {
		fail("package hash mismatch")
	}
	if !result.Resumed {
		fail("expected the download to resume from the seeded partial rather than restart")
	}
	fmt.Println("通过：真实后端上的 Range 续传与整包哈希校验一致。")
}

// seedPartial 只取前半段字节写入 dest，模拟"上次下载到一半"。
func seedPartial(url, device, dest string, want int64) error {
	request, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	request.Header.Set("X-Labex-Device-Id", device)
	request.Header.Set("Range", fmt.Sprintf("bytes=0-%d", want-1))
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusPartialContent {
		return fmt.Errorf("seed request got http %d", response.StatusCode)
	}
	file, err := os.Create(dest)
	if err != nil {
		return err
	}
	defer file.Close()
	written, err := copyN(file, response.Body, want)
	if err != nil {
		return err
	}
	if written != want {
		return fmt.Errorf("seeded %d of %d bytes", written, want)
	}
	return nil
}

func copyN(dst *os.File, src interface{ Read([]byte) (int, error) }, want int64) (int64, error) {
	buffer := make([]byte, 256*1024)
	var written int64
	for written < want {
		chunk := int64(len(buffer))
		if remaining := want - written; remaining < chunk {
			chunk = remaining
		}
		read, err := src.Read(buffer[:chunk])
		if read > 0 {
			if _, writeErr := dst.Write(buffer[:read]); writeErr != nil {
				return written, writeErr
			}
			written += int64(read)
		}
		if err != nil {
			if written >= want {
				break
			}
			return written, err
		}
	}
	return written, nil
}

func fileHashOf(path string) (string, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:]), nil
}

func fail(message string) {
	fmt.Fprintln(os.Stderr, "live-download-check failed: "+message)
	os.Exit(1)
}
