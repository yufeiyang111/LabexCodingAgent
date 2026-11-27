package com.labex.labexagent.sync;

import java.time.Instant;
import java.util.List;

/**
 * 单次同步会话的可变状态（FR-T-03、FR-T-06、FR-T-07）。
 *
 * <p>所有读写都在实例锁内，避免 {@code GET /sync/{ws}/status} 读到半更新的字段组合；
 * 终态（{@code APPLIED}/{@code FAILED}）具有单调不可逆性，迟到的进度与状态帧一律忽略。
 */
public final class SyncSession {

    private final String deviceId;
    private final int projectId;
    private final Instant startedAt;
    /** 签发票据用的对外根地址，来自触发这次同步的 HTTP 请求。 */
    private String baseUrl;
    private SyncSessionRegistry.Phase phase;
    private long latestCursor;
    private long appliedCursor;
    private int fileCount;
    private int payloadBytes;
    private String batchId;
    private String packageHash;
    private List<SyncChunk> chunks = List.of();
    private int conflicts;
    private int skipped;
    private String error;
    private Instant updatedAt;
    private volatile boolean autoTriggered;
    // 进度快照（FR-P-02）。只在内存：进度是瞬时展示信息，落库是 4 次/秒的写放大（D-06）。
    private int progressApplied;
    private int progressTotal;
    private String currentPath;
    private String progressPhase;

    SyncSession(String deviceId, int projectId, long latestCursor) {
        this.deviceId = deviceId;
        this.projectId = projectId;
        this.startedAt = Instant.now();
        this.updatedAt = this.startedAt;
        this.latestCursor = latestCursor;
        this.phase = SyncSessionRegistry.Phase.NOTIFIED;
    }

    public String deviceId() {
        return deviceId;
    }

    public int projectId() {
        return projectId;
    }

    public Instant startedAt() {
        return startedAt;
    }

    public synchronized SyncSessionRegistry.Phase phase() {
        return phase;
    }

    public synchronized long latestCursor() {
        return latestCursor;
    }

    public synchronized long appliedCursor() {
        return appliedCursor;
    }

    public synchronized int fileCount() {
        return fileCount;
    }

    public synchronized int payloadBytes() {
        return payloadBytes;
    }

    public synchronized String batchId() {
        return batchId;
    }

    public synchronized String packageHash() {
        return packageHash;
    }

    public synchronized List<SyncChunk> chunks() {
        return chunks;
    }

    public synchronized int conflicts() {
        return conflicts;
    }

    public synchronized int skipped() {
        return skipped;
    }

    public synchronized String error() {
        return error;
    }

    public boolean isAutoTriggered() {
        return autoTriggered;
    }

    synchronized void markAutoTriggered(boolean value) {
        this.autoTriggered = value;
    }

    synchronized boolean isTerminalPhase() {
        return isTerminal();
    }

    synchronized void clearAutoError() {
        this.error = null;
    }

    synchronized void advanceLatestCursor(long cursor) {
        if (cursor > this.latestCursor) {
            this.latestCursor = cursor;
        }
    }

    synchronized void overrideError(String message) {
        this.error = message;
    }

    public synchronized Instant updatedAt() {
        return updatedAt;
    }

    public synchronized int progressApplied() {
        return progressApplied;
    }

    public synchronized int progressTotal() {
        return progressTotal;
    }

    public synchronized String currentPath() {
        return currentPath;
    }

    public synchronized String progressPhase() {
        return progressPhase;
    }

    public synchronized String baseUrl() {
        return baseUrl;
    }

    /** 记下签票用的对外根地址（代理头优先，与 daemon 实际可达地址一致）。 */
    synchronized void rememberBaseUrl(String value) {
        if (value != null && !value.isBlank()) {
            this.baseUrl = value;
        }
    }

    synchronized void markPulling(long latestCursor) {
        if (isTerminal()) {
            return;
        }
        this.phase = SyncSessionRegistry.Phase.PULLING;
        this.latestCursor = Math.max(this.latestCursor, latestCursor);
        this.updatedAt = Instant.now();
    }

    synchronized void markDelivering(SyncDeliveryService.Delivery delivery) {
        if (isTerminal()) {
            return;
        }
        this.phase = SyncSessionRegistry.Phase.DELIVERING;
        this.fileCount = delivery.fileCount();
        this.payloadBytes = (int) Math.min(Integer.MAX_VALUE, delivery.payloadBytes());
        this.batchId = delivery.chunks().isEmpty()
                ? SyncDeliveryService.batchIdOf(delivery.afterChangeSetId(), delivery.payloadBytes())
                : delivery.chunks().get(0).batchId();
        this.packageHash = delivery.packageHash();
        this.chunks = delivery.chunks();
        this.updatedAt = Instant.now();
    }

    /** daemon 已收齐并校验整包通过，推进到已收齐待应用。 */
    synchronized void markBatchComplete(String batchId, String packageHash) {
        if (isTerminal()) {
            return;
        }
        this.phase = SyncSessionRegistry.Phase.BATCH_COMPLETE;
        if (batchId != null && !batchId.isBlank()) {
            this.batchId = batchId;
        }
        if (packageHash != null && !packageHash.isBlank()) {
            this.packageHash = packageHash;
        }
        this.chunks = List.of();
        this.updatedAt = Instant.now();
    }

    /** 记一条进度；终态之后到达的进度一律忽略，游标只增不减。 */
    synchronized void recordProgress(int applied, int total, String path, String phaseName) {
        if (isTerminal()) {
            return;
        }
        if (applied >= 0) {
            this.progressApplied = Math.max(this.progressApplied, applied);
        }
        if (total > 0) {
            this.progressTotal = Math.max(this.progressTotal, total);
        }
        if (path != null && !path.isBlank()) {
            this.currentPath = path;
        }
        if (phaseName != null && !phaseName.isBlank()) {
            this.progressPhase = phaseName;
        }
        this.updatedAt = Instant.now();
    }

    synchronized void markApplied(long cursor, int conflictCount, int skippedCount) {
        this.phase = SyncSessionRegistry.Phase.APPLIED;
        this.appliedCursor = Math.max(this.appliedCursor, cursor);
        this.conflicts = Math.max(0, conflictCount);
        this.skipped = Math.max(0, skippedCount);
        this.chunks = List.of();
        this.error = null;
        // daemon 只在整页应用完后才发 sync.applied，所以此刻进度必然是满的；
        // 终帧若排在 applied 之后到达会被忽略，这里直接补满，避免 status 出现
        // "phase=applied 但进度停在 97%"。
        if (this.progressTotal > 0) {
            this.progressApplied = this.progressTotal;
            this.progressPhase = "applying";
        }
        this.updatedAt = Instant.now();
    }

    synchronized void recordConflict() {
        this.conflicts++;
        this.updatedAt = Instant.now();
    }

    synchronized void fail(String reason) {
        markFailed(reason);
    }

    synchronized boolean markFailed(String reason) {
        if (isTerminal()) {
            return false;
        }
        this.phase = SyncSessionRegistry.Phase.FAILED;
        this.error = reason;
        this.chunks = List.of();
        this.updatedAt = Instant.now();
        return true;
    }

    synchronized boolean markFailedIfTimedOut(Instant cutoff, String reason) {
        if (isTerminal() || !this.updatedAt.isBefore(cutoff)) {
            return false;
        }
        return markFailed(reason);
    }

    private boolean isTerminal() {
        return this.phase == SyncSessionRegistry.Phase.APPLIED
                || this.phase == SyncSessionRegistry.Phase.FAILED;
    }

    synchronized void touch() {
        this.updatedAt = Instant.now();
    }
}
