package transport

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// 双端共享的传输分片向量由后端生成（后端决定切法），Go 侧断言能复现
// 同样的片数、每片解码长度与 CRC32 校验和。
//
// 为什么必须有它：片长算法、base64 填充、CRC 多项式在 Java 与 Go 里各实现一次。
// 只要有一侧不同，线上表现就是"每次下载都哈希不符"——而两侧各自的单元测试
// 都用自己产出的分片做输入，永远看不见这种偏差。
type transportVectors struct {
	Version           int    `json:"version"`
	FrameLimitBytes   int    `json:"frameLimitBytes"`
	ChunkPayloadBytes int    `json:"chunkPayloadBytes"`
	ChecksumAlgorithm string `json:"checksumAlgorithm"`
	Vectors           []struct {
		Name          string `json:"name"`
		PayloadBytes  int    `json:"payloadBytes"`
		PayloadSHA256 string `json:"payloadSha256"`
		Total         int    `json:"total"`
		Chunks        []struct {
			Seq          int    `json:"seq"`
			DecodedBytes int    `json:"decodedBytes"`
			Checksum     string `json:"checksum"`
		} `json:"chunks"`
	} `json:"vectors"`
}

func TestSharedTransportVectors(t *testing.T) {
	path := filepath.Join("..", "..", "..", "..", "shared", "sync-transport-vectors.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取共享向量失败（%s）：%v", path, err)
	}
	var vectors transportVectors
	if err := json.Unmarshal(raw, &vectors); err != nil {
		t.Fatalf("解析共享向量失败：%v", err)
	}
	if vectors.ChecksumAlgorithm != "crc32-ieee" {
		t.Fatalf("未知的校验算法 %q：Go 侧只实现 crc32-ieee", vectors.ChecksumAlgorithm)
	}

	limits := DefaultTransportLimits()
	if int64(vectors.FrameLimitBytes) != limits.WSSSingleFrameMaxBytes {
		t.Fatalf("向量帧上限 %d 与 Go 实现 %d 不一致",
			vectors.FrameLimitBytes, limits.WSSSingleFrameMaxBytes)
	}
	if int64(vectors.ChunkPayloadBytes) != limits.MaxChunkPayloadBytes() {
		t.Fatalf("向量片长 %d 与 Go 实现 %d 不一致",
			vectors.ChunkPayloadBytes, limits.MaxChunkPayloadBytes())
	}
	if len(vectors.Vectors) == 0 {
		t.Fatal("共享向量为空：文件被截断或被改成空数组都会让本测试永远通过")
	}

	for _, vector := range vectors.Vectors {
		t.Run(vector.Name, func(t *testing.T) {
			payload := transportVectorPayload(vector.PayloadBytes)
			sum := sha256.Sum256(payload)
			if got := hex.EncodeToString(sum[:]); got != vector.PayloadSHA256 {
				t.Fatalf("载荷本身就不一致：want %s, got %s", vector.PayloadSHA256, got)
			}

			frames, err := SplitChunks("ws", "batch", payload, limits)
			if err != nil {
				t.Fatalf("SplitChunks: %v", err)
			}
			if len(frames) != vector.Total {
				t.Fatalf("片数不一致：want %d, got %d", vector.Total, len(frames))
			}
			if len(vector.Chunks) != len(frames) {
				t.Fatalf("向量声明 total=%d 但给了 %d 个分片条目", vector.Total, len(vector.Chunks))
			}
			for index, expected := range vector.Chunks {
				frame := frames[index]
				if frame.Seq != expected.Seq {
					t.Fatalf("第 %d 片 seq 不一致：want %d, got %d", index, expected.Seq, frame.Seq)
				}
				decoded, decodeErr := base64.StdEncoding.DecodeString(frame.Data)
				if decodeErr != nil {
					t.Fatalf("seq %d base64 解码失败：%v", frame.Seq, decodeErr)
				}
				if len(decoded) != expected.DecodedBytes {
					t.Fatalf("seq %d 解码长度不一致：want %d, got %d",
						frame.Seq, expected.DecodedBytes, len(decoded))
				}
				if frame.Checksum != expected.Checksum {
					t.Fatalf("seq %d 校验和不一致：want %s, got %s",
						frame.Seq, expected.Checksum, frame.Checksum)
				}
			}
		})
	}
}

// transportVectorPayload 必须与服务端 SyncTransportVectorsTest.payloadOf 逐字节一致。
// 两端各写一次而不是共享载荷文件：载荷只有 4 MiB，但两个实现各自生成
// 才能证明"同一规则产出同一输入"，而这正是校验和比对的前提。
func transportVectorPayload(size int) []byte {
	payload := make([]byte, size)
	for i := range payload {
		payload[i] = byte((int64(i)*131 + 17) % 256)
	}
	return payload
}
