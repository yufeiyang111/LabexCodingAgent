package sync

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/transport"
)

// batchEnvelope 是 Client 内部解码模型，不是 StateHub 的公开事件。
type batchEnvelope struct {
	WorkspaceID  string                    `json:"workspace_id"`
	BatchID      string                    `json:"batch_id"`
	Channel      string                    `json:"channel"`
	PayloadBytes int64                     `json:"payload_bytes"`
	PackageHash  string                    `json:"package_hash"`
	TotalChunks  int                       `json:"total_chunks"`
	HasMore      bool                      `json:"has_more"`
	NextCursor   WireCursor                `json:"next_cursor"`
	Payload      string                    `json:"payload"`
	Ticket       *transport.DownloadTicket `json:"ticket"`
}

func (c *Client) handleBatch(ctx context.Context, payload json.RawMessage, operationID uint64) error {
	var envelope batchEnvelope
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return fmt.Errorf("decode sync.batch: %w", err)
	}
	if envelope.WorkspaceID == "" {
		return fmt.Errorf("sync.batch without workspace_id")
	}
	c.mu.Lock()
	task, active := c.activeTaskLocked(envelope.WorkspaceID, operationID)
	if !active {
		inactiveErr := c.operationInactiveErrLocked(c.tasks[envelope.WorkspaceID], envelope.WorkspaceID)
		c.mu.Unlock()
		return inactiveErr
	}
	task.awaiting = false
	for id, existing := range c.channels {
		if existing.workspaceID == envelope.WorkspaceID && id != envelope.BatchID {
			delete(c.channels, id)
		}
	}
	if envelope.Channel != "wss-chunked" {
		c.stopDeadlineLocked(task)
	} else {
		task.hasPendingBatch = true
	}
	event := c.eventFor(task, PhaseBatchStarted)
	event.HasMore = envelope.HasMore
	event.Cursor = envelope.NextCursor.AfterChangeSetID
	c.mu.Unlock()
	c.emit(event)
	switch envelope.Channel {
	case "wss-single-frame":
		raw, err := base64.StdEncoding.DecodeString(envelope.Payload)
		if err != nil {
			return fmt.Errorf("decode single frame payload: %w", err)
		}
		actualHash := payloadSHA256(raw)
		if envelope.PackageHash != "" && !strings.EqualFold(actualHash, envelope.PackageHash) {
			return &LifecycleError{Kind: ErrorChecksum, Err: fmt.Errorf("%w: batch %s (expected %s, got %s)",
				transport.ErrPackageHashMismatch, envelope.BatchID, envelope.PackageHash, actualHash)}
		}
		reportHash := envelope.PackageHash
		if reportHash == "" {
			reportHash = actualHash
		}
		if err := c.sendBatchComplete(envelope.WorkspaceID, envelope.BatchID, reportHash, operationID); err != nil {
			return err
		}
		return c.applyPayload(ctx, envelope.WorkspaceID, envelope.NextCursor, raw, envelope.HasMore, operationID)
	case "wss-chunked":
		c.mu.Lock()
		c.channels[envelope.BatchID] = &wireBatch{workspaceID: envelope.WorkspaceID,
			batchID: envelope.BatchID, channel: envelope.Channel, payloadBytes: envelope.PayloadBytes,
			packageHash: envelope.PackageHash, totalChunks: envelope.TotalChunks, hasMore: envelope.HasMore,
			nextCursor: envelope.NextCursor}
		c.mu.Unlock()
		return nil
	case "http-download":
		if envelope.Ticket == nil {
			return fmt.Errorf("http-download batch without ticket")
		}
		return c.applyDownload(ctx, envelope.WorkspaceID, envelope.BatchID, envelope.NextCursor,
			envelope.HasMore, *envelope.Ticket, envelope.PackageHash, operationID)
	default:
		return fmt.Errorf("unknown sync channel %q", envelope.Channel)
	}
}

func (c *Client) handleChunk(ctx context.Context, payload json.RawMessage, operationID uint64) error {
	var frame transport.ChunkFrame
	if err := json.Unmarshal(payload, &frame); err != nil {
		return fmt.Errorf("decode sync.batch.chunk: %w", err)
	}
	c.mu.Lock()
	batch := c.channels[frame.BatchID]
	wsID := frame.WorkspaceID
	if batch != nil && batch.workspaceID != "" {
		wsID = batch.workspaceID
	}
	task, active := c.activeTaskLocked(wsID, operationID)
	if !active {
		if batch != nil {
			delete(c.channels, frame.BatchID)
		}
		inactiveErr := c.operationInactiveErrLocked(c.tasks[wsID], wsID)
		c.mu.Unlock()
		return inactiveErr
	}
	if batch == nil {
		c.mu.Unlock()
		return c.ackMissing(frame.WorkspaceID, frame.BatchID, allSeqs(frame.Total))
	}
	if batch.reassembler == nil {
		batch.reassembler = transport.NewReassembler(c.Engine.Transport, c.Engine.Limits.MaxBatchBytes)
	}
	// Reassembler 的槽位 map 由 Client.mu 串行保护。
	pkg, missing, err := batch.reassembler.Accept(frame)
	nextCursor := batch.nextCursor
	workspaceID := batch.workspaceID
	hasMore := batch.hasMore
	packageHash := batch.packageHash
	totalChunks := batch.totalChunks
	if totalChunks <= 0 {
		totalChunks = frame.Total
	}
	if err == nil && pkg != nil {
		actualHash := payloadSHA256(pkg.Payload)
		if packageHash != "" && !strings.EqualFold(actualHash, packageHash) {
			// 保留 wireBatch 元数据并只清空 reassembler，以便按同一 batch_id 重传全部缺失分片恢复。
			batch.reassembler = nil
			task.hasPendingBatch = false
			c.stopDeadlineLocked(task)
			c.mu.Unlock()
			c.emitOperation(workspaceID, operationID, PhaseChunkReceived)
			if ackErr := c.ackMissing(workspaceID, frame.BatchID, allSeqs(totalChunks)); ackErr != nil {
				return &LifecycleError{Kind: ErrorChecksum, Err: fmt.Errorf("%w: batch %s (expected %s, got %s); ack: %v",
					transport.ErrPackageHashMismatch, frame.BatchID, packageHash, actualHash, ackErr)}
			}
			return &LifecycleError{Kind: ErrorChecksum, Err: fmt.Errorf("%w: batch %s (expected %s, got %s)",
				transport.ErrPackageHashMismatch, frame.BatchID, packageHash, actualHash)}
		}
		delete(c.channels, frame.BatchID)
		task.hasPendingBatch = false
		c.stopDeadlineLocked(task)
		c.mu.Unlock()
		c.emitOperation(workspaceID, operationID, PhaseChunkReceived)
		reportHash := packageHash
		if reportHash == "" {
			reportHash = actualHash
		}
		if err := c.sendBatchComplete(workspaceID, frame.BatchID, reportHash, operationID); err != nil {
			return err
		}
		return c.applyPayload(ctx, workspaceID, nextCursor, pkg.Payload, hasMore, operationID)
	}
	if err != nil && !errors.Is(err, transport.ErrChunkCorrupt) {
		delete(c.channels, frame.BatchID)
		task.hasPendingBatch = false
		c.stopDeadlineLocked(task)
	}
	c.mu.Unlock()
	c.emitOperation(workspaceID, operationID, PhaseChunkReceived)
	if err != nil {
		if errors.Is(err, transport.ErrChunkCorrupt) {
			return wrapLifecycleError(ErrorChecksum, fmt.Errorf("accept chunk seq %d: %w", frame.Seq, err))
		}
		return fmt.Errorf("accept chunk seq %d: %w", frame.Seq, err)
	}
	return c.ackMissing(workspaceID, frame.BatchID, missing)
}
