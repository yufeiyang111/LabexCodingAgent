// client_batch_complete_test.go 测试 sync.batch.complete 与整包哈希校验分支。
package sync

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/applier"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/journal"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/transport"
)

// TestChunkedBatchSendsCompleteBeforeApplied 分片收齐且整包哈希一致时，
// 必须先发 sync.batch.complete（含 workspace_id/batch_id/package_hash），再写盘与发 sync.applied。
func TestChunkedBatchSendsCompleteBeforeApplied(t *testing.T) {
	client, sender, root := newTestClient(t, applier.PolicyStrict)
	ctx := context.Background()

	payload := packageJSON(t, 2, []WireFileEntry{{
		ChangeID: "c1", ChangeSetID: 2, RelativePath: "big.txt", ChangeType: "create",
		BeforeExisted: false, AfterExisted: true, AfterContent: journal.StringPtr(strings.Repeat("x", 500000)),
	}})
	expectedHash := payloadSHA256(payload)
	frames := splitForTest(t, "42", "cs2-5000", payload)

	head, _ := json.Marshal(map[string]any{
		"workspace_id":  "42",
		"batch_id":      "cs2-5000",
		"channel":       "wss-chunked",
		"payload_bytes": len(payload),
		"package_hash":  expectedHash,
		"total_chunks":  len(frames),
		"has_more":      false,
		"next_cursor":   map[string]any{"after_change_set_id": 2, "tail_update_time": "", "tail_change_id": ""},
	})
	if err := client.HandleMessage(ctx, "sync.batch", head); err != nil {
		t.Fatalf("信封: %v", err)
	}
	for index := len(frames) - 1; index >= 0; index-- {
		raw, _ := json.Marshal(frames[index])
		if err := client.HandleMessage(ctx, "sync.batch.chunk", raw); err != nil {
			t.Fatalf("分片 %d: %v", index, err)
		}
	}

	assertFile(t, filepath.Join(root, "big.txt"), strings.Repeat("x", 500000))

	types := sender.types()
	completeIdx, appliedIdx := -1, -1
	for i, typ := range types {
		if typ == "sync.batch.complete" && completeIdx == -1 {
			completeIdx = i
		}
		if typ == "sync.applied" && appliedIdx == -1 {
			appliedIdx = i
		}
	}
	if completeIdx < 0 {
		t.Fatalf("应发出 sync.batch.complete，实际发出 %v", types)
	}
	if appliedIdx < 0 {
		t.Fatalf("应发出 sync.applied，实际发出 %v", types)
	}
	if completeIdx >= appliedIdx {
		t.Fatalf("sync.batch.complete (idx=%d) 必须在 sync.applied (idx=%d) 之前：%v",
			completeIdx, appliedIdx, types)
	}
	completeMsg, _ := sender.lastOf("sync.batch.complete")
	if completeMsg["workspace_id"] != "42" || completeMsg["batch_id"] != "cs2-5000" || completeMsg["package_hash"] != expectedHash {
		t.Fatalf("sync.batch.complete 字段不对：%v", completeMsg)
	}
}

// TestChunkedBatchHashMismatchDoesNotSendCompleteAndRequestsAck 整包哈希不符时
// 必须不发 sync.batch.complete、不写盘、不发 sync.applied，而是回 ack 请求整批重传，并返回 transport.ErrPackageHashMismatch。
func TestChunkedBatchHashMismatchDoesNotSendCompleteAndRequestsAck(t *testing.T) {
	client, sender, root := newTestClient(t, applier.PolicyStrict)
	ctx := context.Background()

	authentic := packageJSON(t, 2, []WireFileEntry{{
		ChangeID: "c1", ChangeSetID: 2, RelativePath: "big.txt", ChangeType: "create",
		BeforeExisted: false, AfterExisted: true, AfterContent: journal.StringPtr(strings.Repeat("x", 500000)),
	}})
	tampered := packageJSON(t, 2, []WireFileEntry{{
		ChangeID: "c1", ChangeSetID: 2, RelativePath: "big.txt", ChangeType: "create",
		BeforeExisted: false, AfterExisted: true, AfterContent: journal.StringPtr(strings.Repeat("y", 500000)),
	}})
	expectedHash := payloadSHA256(authentic)
	tamperedFrames := splitForTest(t, "42", "cs2-5000", tampered)

	head, _ := json.Marshal(map[string]any{
		"workspace_id":  "42",
		"batch_id":      "cs2-5000",
		"channel":       "wss-chunked",
		"payload_bytes": len(authentic),
		"package_hash":  expectedHash,
		"total_chunks":  len(tamperedFrames),
		"has_more":      false,
		"next_cursor":   map[string]any{"after_change_set_id": 2, "tail_update_time": "", "tail_change_id": ""},
	})
	if err := client.HandleMessage(ctx, "sync.batch", head); err != nil {
		t.Fatalf("信封: %v", err)
	}

	var lastErr error
	for _, frame := range tamperedFrames {
		raw, _ := json.Marshal(frame)
		lastErr = client.HandleMessage(ctx, "sync.batch.chunk", raw)
	}
	if !errors.Is(lastErr, transport.ErrPackageHashMismatch) {
		t.Fatalf("整包哈希不符应返回 transport.ErrPackageHashMismatch，实际 %v", lastErr)
	}
	if count := sender.countOf("sync.batch.complete"); count != 0 {
		t.Fatalf("哈希不符绝不能发 sync.batch.complete，实际发出 %d 次", count)
	}
	if count := sender.countOf("sync.applied"); count != 0 {
		t.Fatalf("哈希不符绝不能发 sync.applied，实际发出 %d 次", count)
	}
	if _, err := os.Stat(filepath.Join(root, "big.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("哈希不符绝不能写盘，stat=%v", err)
	}

	ack, ok := sender.lastOf("sync.batch.ack")
	if !ok {
		t.Fatalf("哈希不符后应发 sync.batch.ack 请求重传，实际发出 %v", sender.types())
	}
	missing, _ := ack["missing_seqs"].([]any)
	if len(missing) != len(tamperedFrames) {
		t.Fatalf("应请求重传全部分片（%d 片），实际 %v", len(tamperedFrames), missing)
	}

	// 重传正确分片后应能恢复完成。
	authenticFrames := splitForTest(t, "42", "cs2-5000", authentic)
	for _, frame := range authenticFrames {
		raw, _ := json.Marshal(frame)
		if err := client.HandleMessage(ctx, "sync.batch.chunk", raw); err != nil {
			t.Fatalf("重传分片失败: %v", err)
		}
	}
	if count := sender.countOf("sync.batch.complete"); count != 1 {
		t.Fatalf("重传成功后应发 1 次 sync.batch.complete，实际 %d", count)
	}
	if count := sender.countOf("sync.applied"); count != 1 {
		t.Fatalf("重传成功后应发 1 次 sync.applied，实际 %d", count)
	}
	assertFile(t, filepath.Join(root, "big.txt"), strings.Repeat("x", 500000))
}

// TestSingleFrameBatchCompleteAndHashMismatch 单帧通道同样校验整包哈希且 complete 在 applied 之前。
func TestSingleFrameBatchCompleteAndHashMismatch(t *testing.T) {
	client, sender, root := newTestClient(t, applier.PolicyStrict)
	ctx := context.Background()

	payload := packageJSON(t, 1, []WireFileEntry{{
		ChangeID: "c1", ChangeSetID: 1, RelativePath: "a.txt", ChangeType: "create",
		BeforeExisted: false, AfterExisted: true, AfterContent: journal.StringPtr("hello\n"),
	}})
	badEnv, _ := json.Marshal(map[string]any{
		"workspace_id": "42", "batch_id": "cs1-bad", "channel": "wss-single-frame",
		"payload_bytes": len(payload), "package_hash": strings.Repeat("0", 64),
		"has_more": false, "next_cursor": map[string]any{"after_change_set_id": 1},
		"payload": base64.StdEncoding.EncodeToString(payload),
	})
	if err := client.HandleMessage(ctx, "sync.batch", badEnv); !errors.Is(err, transport.ErrPackageHashMismatch) {
		t.Fatalf("单帧哈希不符应返回 transport.ErrPackageHashMismatch，实际 %v", err)
	}
	if sender.countOf("sync.batch.complete") != 0 || sender.countOf("sync.applied") != 0 {
		t.Fatalf("哈希不符不应发 complete/applied：%v", sender.types())
	}
	if _, err := os.Stat(filepath.Join(root, "a.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("哈希不符不应写盘：%v", err)
	}

	goodHash := payloadSHA256(payload)
	goodEnv, _ := json.Marshal(map[string]any{
		"workspace_id": "42", "batch_id": "cs1-good", "channel": "wss-single-frame",
		"payload_bytes": len(payload), "package_hash": goodHash,
		"has_more": false, "next_cursor": map[string]any{"after_change_set_id": 1},
		"payload": base64.StdEncoding.EncodeToString(payload),
	})
	if err := client.HandleMessage(ctx, "sync.batch", goodEnv); err != nil {
		t.Fatalf("单帧正确哈希失败: %v", err)
	}
	types := sender.types()
	completeIdx, appliedIdx := -1, -1
	for i, typ := range types {
		if typ == "sync.batch.complete" {
			completeIdx = i
		}
		if typ == "sync.applied" {
			appliedIdx = i
		}
	}
	if completeIdx < 0 || appliedIdx < 0 || completeIdx >= appliedIdx {
		t.Fatalf("单帧也应先 complete 后 applied：%v", types)
	}
}
