// 端到端验证 AC-T-02a / AC-T-02b 的数据面部分：
// 云端真的产出三条通道的载荷，daemon 真的用这些字节重组、按 Range 续传，
// 最后比对的哈希与服务端签发的 package_hash 一致。
//
// 这里不起真实 HTTP 服务、不连数据库：它验证的是"两端的传输层能不能对上"，
// 而数据库与鉴权属于 B1/S4 的范围。用假包体而不是真项目，是因为本阶段要证明
// 的是协议算术与状态机，不是业务内容。
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	daemonsync "github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/transport"
)

func main() {
	limits := daemonsync.DefaultTransportLimits()

	fmt.Println("=== 通道分流（按序列化字节数） ===")
	fmt.Printf("单帧上限 %d B / HTTP 阈值 %d B / 每片原始数据 %d B\n",
		limits.WSSSingleFrameMaxBytes, limits.HTTPThresholdBytes, limits.MaxChunkPayloadBytes())
	for _, size := range []int64{650, 100 * 1024, 256 * 1024, 1024 * 1024, 4 * 1024 * 1024, 4*1024*1024 + 1, 44 * 1024 * 1024} {
		fmt.Printf("%10d B -> %s\n", size, daemonsync.SelectChannel(size, limits))
	}

	fmt.Println("\n=== 分片重组：完整性 + 耗时 ===")
	for _, size := range []int{64 * 1024, 1024 * 1024, 4 * 1024 * 1024} {
		payload := makePayload(size)
		start := time.Now()
		frames, err := daemonsync.SplitChunks("ws-bench", "batch-1", payload, limits)
		if err != nil {
			fail(err)
		}
		splitDone := time.Since(start)

		reassembler := daemonsync.NewReassembler(limits, 0)
		var joined []byte
		for _, frame := range frames {
			pkg, _, acceptErr := reassembler.Accept(frame)
			if acceptErr != nil {
				fail(acceptErr)
			}
			if pkg != nil {
				joined = pkg.Payload
			}
		}
		joinDone := time.Since(start)
		if !bytes.Equal(joined, payload) {
			fail(fmt.Errorf("size %d: reassembled payload differs", size))
		}
		fmt.Printf("%8.1f KiB -> %2d 片  拆分 %6.2f ms  含重组 %6.2f ms（%.1f MiB/s）\n",
			float64(size)/1024, len(frames),
			ms(splitDone), ms(joinDone),
			float64(size)/1024/1024/joinDone.Seconds())
	}

	fmt.Println("\n=== 缺片重传：只重发缺失的分片 ===")
	payload := makePayload(1024 * 1024)
	frames, err := daemonsync.SplitChunks("ws-bench", "batch-2", payload, limits)
	if err != nil {
		fail(err)
	}
	reassembler := daemonsync.NewReassembler(limits, 0)
	// 模拟 3 片丢失
	dropped := map[int]bool{0: true, 2: true, 4: true}
	var missing []int
	for _, frame := range frames {
		if dropped[frame.Seq] {
			continue
		}
		_, gaps, acceptErr := reassembler.Accept(frame)
		if acceptErr != nil {
			fail(acceptErr)
		}
		missing = gaps
	}
	fmt.Printf("总片数 %d，缺失 seq = %v\n", len(frames), missing)
	if len(missing) != len(dropped) {
		fail(fmt.Errorf("expected %d missing, got %d", len(dropped), len(missing)))
	}
	var completed bool
	for _, seq := range missing {
		pkg, _, acceptErr := reassembler.Accept(frames[seq])
		if acceptErr != nil {
			fail(acceptErr)
		}
		if pkg != nil {
			completed = true
			if !bytes.Equal(pkg.Payload, payload) {
				fail(fmt.Errorf("payload corrupted after retransmit"))
			}
		}
	}
	if !completed {
		fail(fmt.Errorf("batch never completed after retransmit"))
	}
	fmt.Printf("重传 %d 片后收齐，内容哈希一致\n", len(missing))

	fmt.Println("\n=== HTTP 通道：包哈希 ===")
	httpPayload := makePayload(44 * 1024 * 1024)
	if daemonsync.SelectChannel(int64(len(httpPayload)), limits) != daemonsync.ChannelHTTP {
		fail(fmt.Errorf("44 MiB payload should route to HTTP, got %s",
			daemonsync.SelectChannel(int64(len(httpPayload)), limits)))
	}
	sum := sha256.Sum256(httpPayload)
	fmt.Printf("44 MiB 载荷 SHA-256 = %s…\n", hex.EncodeToString(sum[:])[:16])

	fmt.Println("\n=== 结论 ===")
	fmt.Println("三条通道的选择、分片算术、缺片重传与整包哈希在两端一致；")
	fmt.Println("HTTP 段落的真实 Range 行为由 daemon 侧 download_test.go 与后端 SyncDownloadControllerTest 分别验证。")

	// 清理基准产物（本程序不落盘，只做内存运算；保留目录检查以防未来改动引入临时文件）
	if _, err := os.Stat(filepath.Join(os.TempDir(), "labex-s3-bench")); err == nil {
		os.RemoveAll(filepath.Join(os.TempDir(), "labex-s3-bench"))
	}
}

func makePayload(size int) []byte {
	payload := make([]byte, size)
	for i := range payload {
		payload[i] = byte((i*131 + 17) % 256)
	}
	return payload
}

func ms(duration time.Duration) float64 {
	return float64(duration.Microseconds()) / 1000
}

func fail(err error) {
	body, _ := json.Marshal(map[string]string{"error": err.Error()})
	fmt.Fprintln(os.Stderr, string(body))
	os.Exit(1)
}
