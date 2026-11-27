package com.labex.labexagent.sync;

import java.time.Duration;
import java.time.Instant;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import java.util.function.BiConsumer;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.scheduling.annotation.Scheduled;
import org.springframework.stereotype.Service;

/**
 * 进行中的同步会话（FR-T-03、FR-T-07）。
 *
 * <p>一次同步横跨多个消息：{@code pull → notify → sync.pull → batch* → batch.complete → applied}。
 * 这些消息之间没有事务，所以必须由本注册表记住"这次同步现在到哪了"，
 * 否则 {@code GET /sync/{ws}/status} 无法回答"设备走到哪一步"（FR-D-03 三态）。
 * 持久游标在 {@code t_agent_device_sync_cursor.applied_cursor}，会话仅放内存。
 */
@Service
public class SyncSessionRegistry {

    private static final Logger log = LoggerFactory.getLogger(SyncSessionRegistry.class);

    /** 一次同步的阶段。取值直接进 status 响应，前端按它展示文案。 */
    public enum Phase {
        /** 已投递 sync.notify，等 daemon 发回 sync.pull。 */
        NOTIFIED,
        /** 已收到 sync.pull，正在准备载荷。 */
        PULLING,
        /** 载荷已发出，等 sync.batch.complete / sync.applied。 */
        DELIVERING,
        /** daemon 已收齐整包并通过哈希校验，等待写盘与 sync.applied。 */
        BATCH_COMPLETE,
        /** daemon 回报已应用。终态。 */
        APPLIED,
        /** 超时或显式失败。终态。 */
        FAILED
    }

    private final SyncTriggerProperties properties;
    private final Map<String, SyncSession> sessions = new ConcurrentHashMap<>();
    private volatile BiConsumer<SyncSession, String> failureListener;

    public SyncSessionRegistry(SyncTriggerProperties properties) {
        this.properties = properties;
    }

    /** 注册会话进入 FAILED 终态时的通知回调（如自动同步连续失败计数）。 */
    public void registerFailureListener(BiConsumer<SyncSession, String> listener) {
        this.failureListener = listener;
    }

    /**
     * 建立或复用会话的结果。
     *
     * <p>{@code created=false} 表示"已有进行中的同步"，调用方必须据此跳过投递：
     * 只看 {@code phase} 判断不出"新建"与"连点复用"，因为两者初始相位都是 {@code NOTIFIED}。
     */
    public record BeginResult(SyncSession session, boolean created) {
    }

    /**
     * 建立或复用会话（FR-T-07 单飞判定）。
     *
     * <p>已有活动会话时直接返回它；已结束（APPLIED/FAILED）或超时的会话会被新会话替换。
     */
    public BeginResult begin(String deviceId, int projectId, long latestCursor) {
        return begin(deviceId, projectId, latestCursor, false);
    }

    public BeginResult beginAuto(String deviceId, int projectId, long latestCursor) {
        return begin(deviceId, projectId, latestCursor, true);
    }

    public BeginResult begin(String deviceId, int projectId, long latestCursor, boolean autoTriggered) {
        String key = keyOf(deviceId, projectId);
        boolean[] created = new boolean[1];
        SyncSession session = sessions.compute(key, (ignored, existing) -> {
            if (existing != null && isActive(existing)) {
                existing.touch();
                existing.advanceLatestCursor(latestCursor);
                return existing;
            }
            created[0] = true;
            SyncSession next = new SyncSession(deviceId, projectId, latestCursor);
            next.markAutoTriggered(autoTriggered);
            return next;
        });
        return new BeginResult(session, created[0]);
    }

    /** 将尚未发出通知、仅转入离线队列的自动会话摘除，避免误触发超时失败。 */
    public void abandonUnstartedAutoSession(String deviceId, int projectId, SyncSession target) {
        if (deviceId == null || target == null) {
            return;
        }
        sessions.remove(keyOf(deviceId, projectId), target);
    }

    /** 当收到无活跃会话的显式失败回报时新建 FAILED 会话（避免被历史已终态会话吞掉）。 */
    public SyncSession recordExplicitFailure(String deviceId, int projectId, long latestCursor,
                                             boolean autoTriggered, String reason) {
        String key = keyOf(deviceId, projectId);
        SyncSession fresh = new SyncSession(deviceId, projectId, latestCursor);
        fresh.markAutoTriggered(autoTriggered);
        sessions.put(key, fresh);
        failSession(fresh, reason);
        return fresh;
    }

    /** 统一通过本入口把会话推进到 FAILED，并在首次进入终态时触发失败监听。 */
    public boolean failSession(SyncSession session, String reason) {
        if (session == null || !session.markFailed(reason)) {
            return false;
        }
        notifyFailureListener(session, reason);
        return true;
    }

    /** 用户显式切换档位后，清理内存里残留的过期自动降级失败状态。 */
    public void clearAutoFailureStatus(int projectId) {
        String suffix = "|" + projectId;
        sessions.entrySet().removeIf(entry -> {
            if (!entry.getKey().endsWith(suffix)) {
                return false;
            }
            SyncSession session = entry.getValue();
            return session != null && session.phase() == Phase.FAILED && session.isAutoTriggered();
        });
    }

    private void notifyFailureListener(SyncSession session, String reason) {
        BiConsumer<SyncSession, String> listener = this.failureListener;
        if (listener != null) {
            listener.accept(session, reason);
        }
    }

    public SyncSession find(String deviceId, int projectId) {
        return sessions.get(keyOf(deviceId, projectId));
    }

    /** 该 workspace 是否已有进行中的同步（FR-T-07 判定）。 */
    public boolean hasActive(String deviceId, int projectId) {
        SyncSession session = find(deviceId, projectId);
        return session != null && isActive(session);
    }

    /** 最近一次会话，无论是否已结束；供 status 展示"上次同步结果"。 */
    public SyncSession latest(String deviceId, int projectId) {
        return sessions.get(keyOf(deviceId, projectId));
    }

    /** 某台设备的全部会话，用于按 batch_id 反查（ack 只带 batch_id）。 */
    public List<SyncSession> findByDevice(String deviceId) {
        if (deviceId == null || deviceId.isBlank()) {
            return List.of();
        }
        String prefix = deviceId + "|";
        return sessions.entrySet().stream()
                .filter(entry -> entry.getKey().startsWith(prefix))
                .map(Map.Entry::getValue)
                .toList();
    }

    private boolean isActive(SyncSession session) {
        Phase phase = session.phase();
        if (phase == Phase.APPLIED || phase == Phase.FAILED) {
            return false;
        }
        Duration limit = properties.getApplyTimeout();
        return session.updatedAt().plus(limit).isAfter(Instant.now());
    }

    /** 扫描超时会话并标为 FAILED，避免 status 永远停在旧相位（FR-T-06）。 */
    @Scheduled(fixedDelayString = "${labex-agent.sync.trigger.timeout-scan-interval-ms:5000}")
    public void failTimedOutSessions() {
        failTimedOutSessions(Instant.now());
    }

    void failTimedOutSessions(Instant now) {
        Duration timeout = properties.getApplyTimeout();
        Instant cutoff = now.minus(timeout);
        String reason = timeoutReason(timeout);
        int failedCount = 0;
        for (SyncSession session : sessions.values()) {
            if (session.markFailedIfTimedOut(cutoff, reason)) {
                failedCount++;
                log.warn("SYNC_SESSION_TIMED_OUT deviceId={} projectId={} timeout={}",
                        session.deviceId(), session.projectId(), timeout);
                notifyFailureListener(session, reason);
            }
        }
        if (failedCount > 0) {
            log.info("SYNC_SESSIONS_TIMED_OUT count={} timeout={}", failedCount, timeout);
        }
    }

    private static String timeoutReason(Duration timeout) {
        long seconds = timeout.toSeconds();
        if (seconds > 0) {
            return "同步超时：设备在 " + seconds + " 秒内没有回报";
        }
        return "同步超时：设备在 " + Math.max(1L, timeout.toMillis()) + " 毫秒内没有回报";
    }

    /** 清理过期会话（保留期比 apply 超时长，供 status 展示上次结果）。 */
    @Scheduled(fixedDelayString = "${labex-agent.sync.trigger.session-cleanup-interval-ms:60000}")
    public void purgeExpired() {
        Instant cutoff = Instant.now().minus(properties.getSessionRetention());
        int before = sessions.size();
        sessions.entrySet().removeIf(entry -> entry.getValue().updatedAt().isBefore(cutoff));
        int removed = before - sessions.size();
        if (removed > 0) {
            log.debug("SYNC_SESSIONS_PURGED count={} remaining={}", removed, sessions.size());
        }
    }

    /** 活动会话数，供监控与测试。 */
    public int activeSessionCount() {
        return (int) sessions.values().stream().filter(this::isActive).count();
    }

    private static String keyOf(String deviceId, int projectId) {
        return deviceId + "|" + projectId;
    }
}
