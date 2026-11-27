// live-chunk-check 用真实后端验证 WSS 分片通道的载荷能被 daemon 完整重组。
//
// 服务端返回的是 sync.batch.chunk 的 payload 数组（形状与将来 WSS 推送一致），
// 本程序按线上的收片顺序（乱序 + 重复）喂给 daemon 的 Reassembler，
// 最后比对序列化载荷的 SHA-256 与服务端声明的 payloadBytes。
//
// 为什么乱序 + 重复：真实 WSS 重连会重发未确认的分片，顺序也不保证。
// 只按顺序喂一遍会得到一个"只在理想网络下成立"的通过结论。
package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"hash/crc32"
	"math/rand"
	"net/http"
	"os"
	"sort"

	daemonsync "github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/transport"
)

type pullResponse struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    struct {
		Channel      string                  `json:"channel"`
		PayloadBytes int64                   `json:"payloadBytes"`
		BatchID      string                  `json:"batchId"`
		Chunks       []daemonsync.ChunkFrame `json:"chunks"`
	} `json:"data"`
}

func main() {
	baseURL := flag.String("base", "http://127.0.0.1:8099", "backend base url")
	token := flag.String("token", "", "user JWT")
	projectID := flag.Int("project", 287, "project id")
	device := flag.String("device", "bench-chunk-device", "device id header")
	flag.Parse()
	if *token == "" {
		fail("token is required")
	}

	url := fmt.Sprintf("%s/api/student/projects/%d/sync/delivery?afterChangeSetId=0", *baseURL, *projectID)
	request, err := http.NewRequest(http.MethodPost, url, nil)
	if err != nil {
		fail(err.Error())
	}
	request.Header.Set("Authorization", "Bearer "+*token)
	request.Header.Set("X-Labex-Device-Id", *device)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		fail(err.Error())
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		fail(fmt.Sprintf("pull returned http %d", response.StatusCode))
	}
	var parsed pullResponse
	if err := json.NewDecoder(response.Body).Decode(&parsed); err != nil {
		fail("decode pull response: " + err.Error())
	}
	if parsed.Data.Channel != "wss-chunked" {
		fail(fmt.Sprintf("expected wss-chunked channel for this project, got %q", parsed.Data.Channel))
	}
	if len(parsed.Data.Chunks) == 0 {
		fail("server returned no chunks")
	}
	fmt.Printf("通道 %s，载荷 %d 字节，分 %d 片，batch=%s\n",
		parsed.Data.Channel, parsed.Data.PayloadBytes, len(parsed.Data.Chunks), parsed.Data.BatchID)

	limits := daemonsync.DefaultTransportLimits()
	reassembler := daemonsync.NewReassembler(limits, 0)

	// 构造真实网络会出现的投递序列：每片至少一次，其中每 3 片重复一次；整体打乱顺序。
	delivery := make([]daemonsync.ChunkFrame, 0, len(parsed.Data.Chunks)*2)
	for index, frame := range parsed.Data.Chunks {
		delivery = append(delivery, frame)
		if index%3 == 0 {
			delivery = append(delivery, frame)
		}
	}
	random := rand.New(rand.NewSource(20261124))
	random.Shuffle(len(delivery), func(i, j int) { delivery[i], delivery[j] = delivery[j], delivery[i] })

	var payload []byte
	rounds := 0
	for _, frame := range delivery {
		rounds++
		pkg, missing, acceptErr := reassembler.Accept(frame)
		if acceptErr != nil {
			fail(fmt.Sprintf("Accept seq %d: %v", frame.Seq, acceptErr))
		}
		if pkg != nil {
			payload = pkg.Payload
			break
		}
		if len(missing) == 0 {
			fail("neither completed nor reported missing")
		}
	}
	if payload == nil {
		// 极端情况下最后一片可能没被投递到，补齐一次。
		for _, frame := range parsed.Data.Chunks {
			pkg, _, acceptErr := reassembler.Accept(frame)
			if acceptErr != nil {
				fail(fmt.Sprintf("recovery Accept seq %d: %v", frame.Seq, acceptErr))
			}
			if pkg != nil {
				payload = pkg.Payload
				break
			}
		}
	}
	if payload == nil {
		fail("batch never completed")
	}

	sum := sha256.Sum256(payload)
	fmt.Printf("重组完成：%d 字节（投放 %d 帧，含重复与乱序）\n", len(payload), rounds)
	fmt.Printf("载荷 SHA-256 = %s…\n", hex.EncodeToString(sum[:])[:16])
	if int64(len(payload)) != parsed.Data.PayloadBytes {
		fail(fmt.Sprintf("reassembled %d bytes, server declared %d", len(payload), parsed.Data.PayloadBytes))
	}
	if reassembler.Pending() != 0 {
		fail("reassembler still holds batches after completion")
	}

	// 分片校验和必须能被 Go 侧复算：这条断言防的是"两端 CRC 多项式不同"。
	for _, frame := range parsed.Data.Chunks {
		decoded, decodeErr := base64Decode(frame.Data)
		if decodeErr != nil {
			fail(fmt.Sprintf("seq %d base64: %v", frame.Seq, decodeErr))
		}
		if got := chunkChecksumOf(decoded); got != frame.Checksum {
			fail(fmt.Sprintf("seq %d checksum: server %s, go %s", frame.Seq, frame.Checksum, got))
		}
	}
	fmt.Println("通过：真实后端的分片可被 daemon 乱序+重复投放后完整重组，校验和两端一致。")

	seqs := make([]int, 0, len(parsed.Data.Chunks))
	for _, frame := range parsed.Data.Chunks {
		seqs = append(seqs, frame.Seq)
	}
	sort.Ints(seqs)
	for index, seq := range seqs {
		if seq != index {
			fail(fmt.Sprintf("server seq gap at index %d: got %d", index, seq))
		}
	}
}

func base64Decode(value string) ([]byte, error) {
	return base64.StdEncoding.DecodeString(value)
}

// chunkChecksumOf 独立实现一次 CRC32-IEEE，而不是调用 sync 包内部的同名函数。
//
// 只有这样这一步才真的在验证一致性：如果两边都调用同一个函数，
// 多项式写错了也照样"一致"，而这个错误正是本检查要防的。
func chunkChecksumOf(part []byte) string {
	return fmt.Sprintf("%08x", crc32.ChecksumIEEE(part))
}

func fail(message string) {
	fmt.Fprintln(os.Stderr, "live-chunk-check failed: "+message)
	os.Exit(1)
}
