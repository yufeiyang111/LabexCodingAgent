package com.labex.labexagent.sync;

import com.labex.labexagent.device.DeviceMessageSender;
import com.labex.labexagent.device.DevicePendingNotifier;
import java.time.Instant;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import java.util.function.IntPredicate;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.scheduling.annotation.Scheduled;
import org.springframework.stereotype.Service;

/**
 * {@code sync.notify} 的投递与离线排队（FR-T-01、FR-T-04、FR-T-05、design §6.2）。
 *
 * <h2>手动与自动队列隔离（FR-T-04）</h2>
 * <p>同一 project 在同一设备的离线槽位上独立记录 {@code manualPending} 与 {@code autoPending}：
 * 关闭 L2 或降级回 L1 时只撤销 {@code autoPending}；若用户手动点过「同步到本地」，
 * 对应的 {@code manualPending} 请求完整保留、不被误删。
 */
@Service
public class SyncNotifyService implements DevicePendingNotifier {

    private static final Logger log = LoggerFactory.getLogger(SyncNotifyService.class);

    /** 一次通知的投递结果。{@code queued=true} 时 UI 必须显示"已排队"而不是"已完成"（FR-D-03）。 */
    public record NotifyOutcome(boolean delivered, boolean queued, int queueDepth, String reason) {
    }

    /** 排队中的项目通知槽位：兼容旧单态访问字段，同时严格区分 manual 与 auto 来源。 */
    public record QueuedNotify(int projectId, String workspaceId, long latestCursor,
                               long changeSetCount, Instant queuedAt,
                               boolean manualPending, long manualCursor, long manualChangeSetCount,
                               boolean autoPending, long autoCursor, long autoChangeSetCount) {

        public QueuedNotify(int projectId, String workspaceId, long latestCursor,
                            long changeSetCount, Instant queuedAt) {
            this(projectId, workspaceId, latestCursor, changeSetCount, queuedAt,
                    true, latestCursor, changeSetCount, false, 0L, 0L);
        }

        public TriggerSource primarySource() {
            return manualPending ? TriggerSource.MANUAL : TriggerSource.AUTO;
        }
    }

    private final DeviceMessageSender sender;
    private final SyncTriggerProperties properties;
    /** deviceId → (projectId → 排队槽位)。按插入顺序迭代以便 FIFO 淘汰与 TTL 清理。 */
    private final Map<String, LinkedHashMap<Integer, QueuedNotify>> queues = new ConcurrentHashMap<>();
    private volatile IntPredicate autoSyncEnabledChecker = projectId -> true;

    public SyncNotifyService(DeviceMessageSender sender, SyncTriggerProperties properties) {
        this.sender = sender;
        this.properties = properties;
    }

    /** 注册当前项目是否处于 L2 的校验回调，供重连 flush/pending_counts 拦截过期自动通知。 */
    public void registerAutoSyncChecker(IntPredicate checker) {
        this.autoSyncEnabledChecker = checker == null ? (id -> true) : checker;
    }

    /** 手动触发投递一次 {@code sync.notify}（兼容旧 5 参入口）。 */
    public NotifyOutcome notify(String deviceId, int projectId, String workspaceId,
                                long latestCursor, long changeSetCount) {
        return notify(deviceId, projectId, workspaceId, latestCursor, changeSetCount, TriggerSource.MANUAL);
    }

    /** 按显式来源投递或离线入队一次 {@code sync.notify}。 */
    public NotifyOutcome notify(String deviceId, int projectId, String workspaceId,
                                long latestCursor, long changeSetCount, TriggerSource source) {
        TriggerSource effective = source == null ? TriggerSource.MANUAL : source;
        boolean sent = sender.sendToDevice(deviceId, "sync.notify",
                idempotencyKey(deviceId, projectId, latestCursor),
                Map.of("workspace_id", workspaceId,
                        "latest_cursor", latestCursor,
                        "changeset_count", changeSetCount,
                        "trigger", triggerLabel(effective)));
        if (sent) {
            removeQueued(deviceId, projectId);
            log.info("SYNC_NOTIFY_DELIVERED deviceId={} projectId={} latestCursor={} trigger={}",
                    deviceId, projectId, latestCursor, triggerLabel(effective));
            return new NotifyOutcome(true, false, queueDepth(deviceId), null);
        }
        int depth = enqueue(deviceId, projectId, workspaceId, latestCursor, changeSetCount, effective);
        log.info("SYNC_NOTIFY_QUEUED deviceId={} projectId={} latestCursor={} depth={} trigger={}",
                deviceId, projectId, latestCursor, depth, triggerLabel(effective));
        return new NotifyOutcome(false, true, depth, "device offline");
    }

    /** 设备上线时取走全部有效排队通知（已跳过因关闭 L2 而失效的纯自动项）。 */
    public List<QueuedNotify> drain(String deviceId) {
        LinkedHashMap<Integer, QueuedNotify> queued = queues.remove(deviceId);
        if (queued == null || queued.isEmpty()) {
            return List.of();
        }
        List<QueuedNotify> drained = new ArrayList<>(queued.size());
        for (QueuedNotify item : queued.values()) {
            if (isEffective(item)) {
                drained.add(item);
            } else {
                log.info("SYNC_STALE_AUTO_NOTIFY_FILTERED deviceId={} projectId={} cursor={}",
                        deviceId, item.projectId(), item.autoCursor());
            }
        }
        log.info("SYNC_QUEUE_DRAINED deviceId={} count={}", deviceId, drained.size());
        return drained;
    }

    @Override
    public int pendingCount(String deviceId) {
        return queueDepth(deviceId);
    }

    @Override
    public List<String> pendingWorkspaceIds(String deviceId) {
        LinkedHashMap<Integer, QueuedNotify> queued = queues.get(deviceId);
        if (queued == null) {
            return List.of();
        }
        synchronized (queued) {
            List<String> ids = new ArrayList<>(queued.size());
            for (QueuedNotify item : queued.values()) {
                if (isEffective(item)) {
                    ids.add(item.workspaceId());
                }
            }
            return List.copyOf(ids);
        }
    }

    @Override
    public int flush(String deviceId) {
        int sent = 0;
        for (QueuedNotify notify : drain(deviceId)) {
            TriggerSource source = notify.primarySource();
            boolean ok = sender.sendToDevice(deviceId, "sync.notify",
                    idempotencyKey(deviceId, notify.projectId(), notify.latestCursor()),
                    Map.of("workspace_id", notify.workspaceId(),
                            "latest_cursor", notify.latestCursor(),
                            "changeset_count", notify.changeSetCount(),
                            "trigger", triggerLabel(source)));
            if (ok) {
                sent++;
            } else {
                log.info("SYNC_QUEUE_FLUSH_FAILED deviceId={} projectId={} trigger={}",
                        deviceId, notify.projectId(), triggerLabel(source));
            }
        }
        return sent;
    }

    @Override
    public SyncNotifyDispatch dispatchSyncNotify(String deviceId, int projectId, String workspaceId,
                                                 long latestCursor, long changeSetCount, TriggerSource source) {
        NotifyOutcome outcome = notify(deviceId, projectId, workspaceId, latestCursor, changeSetCount, source);
        return new SyncNotifyDispatch(outcome.delivered(), outcome.queued(),
                outcome.queueDepth(), outcome.reason());
    }

    /**
     * 仅撤销指定项目在所有设备离线队列中的自动触发（L2）通知（FR-T-04）。
     *
     * <p>若同一项目同时存在用户手动触发的同步请求，则保留手动请求与手动游标，绝不误删。
     */
    @Override
    public int cancelQueuedAutoForProject(int projectId) {
        int cancelledAuto = 0;
        for (Map.Entry<String, LinkedHashMap<Integer, QueuedNotify>> entry : queues.entrySet()) {
            LinkedHashMap<Integer, QueuedNotify> queued = entry.getValue();
            boolean becameEmpty = false;
            synchronized (queued) {
                QueuedNotify existing = queued.get(projectId);
                if (existing != null && existing.autoPending()) {
                    cancelledAuto++;
                    if (existing.manualPending()) {
                        queued.put(projectId, new QueuedNotify(
                                projectId, existing.workspaceId(), existing.manualCursor(),
                                existing.manualChangeSetCount(), existing.queuedAt(),
                                true, existing.manualCursor(), existing.manualChangeSetCount(),
                                false, 0L, 0L));
                    } else {
                        queued.remove(projectId);
                        becameEmpty = queued.isEmpty();
                    }
                }
            }
            if (becameEmpty) {
                queues.remove(entry.getKey(), queued);
            }
        }
        if (cancelledAuto > 0) {
            log.info("SYNC_AUTO_QUEUE_CANCELLED projectId={} cancelled={}", projectId, cancelledAuto);
        }
        return cancelledAuto;
    }

    /** 清理单个设备上的指定项目整槽位排队通知。 */
    public boolean cancelQueued(String deviceId, int projectId) {
        LinkedHashMap<Integer, QueuedNotify> queued = queues.get(deviceId);
        if (queued == null) {
            return false;
        }
        boolean removed = false;
        boolean becameEmpty = false;
        synchronized (queued) {
            if (queued.remove(projectId) != null) {
                removed = true;
                becameEmpty = queued.isEmpty();
            }
        }
        if (becameEmpty) {
            queues.remove(deviceId, queued);
        }
        if (removed) {
            log.info("SYNC_QUEUE_CANCELLED deviceId={} projectId={}", deviceId, projectId);
        }
        return removed;
    }

    /** 当前设备上仍有效（含手动或仍开启 L2 的自动）待办项目数。 */
    public int queueDepth(String deviceId) {
        LinkedHashMap<Integer, QueuedNotify> queued = queues.get(deviceId);
        if (queued == null) {
            return 0;
        }
        synchronized (queued) {
            int count = 0;
            for (QueuedNotify item : queued.values()) {
                if (isEffective(item)) {
                    count++;
                }
            }
            return count;
        }
    }

    private int enqueue(String deviceId, int projectId, String workspaceId,
                        long latestCursor, long changeSetCount, TriggerSource source) {
        LinkedHashMap<Integer, QueuedNotify> queued =
                queues.computeIfAbsent(deviceId, ignored -> new LinkedHashMap<>());
        Instant now = Instant.now();
        synchronized (queued) {
            QueuedNotify prev = queued.remove(projectId);
            boolean manualPending = (prev != null && prev.manualPending()) || source == TriggerSource.MANUAL;
            long manualCursor = source == TriggerSource.MANUAL
                    ? latestCursor : (prev != null ? prev.manualCursor() : 0L);
            long manualCount = source == TriggerSource.MANUAL
                    ? changeSetCount : (prev != null ? prev.manualChangeSetCount() : 0L);

            boolean autoPending = (prev != null && prev.autoPending()) || source == TriggerSource.AUTO;
            long autoCursor = source == TriggerSource.AUTO
                    ? latestCursor : (prev != null ? prev.autoCursor() : 0L);
            long autoCount = source == TriggerSource.AUTO
                    ? changeSetCount : (prev != null ? prev.autoChangeSetCount() : 0L);

            long effectiveCursor = Math.max(manualPending ? manualCursor : 0L, autoPending ? autoCursor : 0L);
            long effectiveCount = effectiveCursor == autoCursor && autoPending && (!manualPending || autoCursor >= manualCursor)
                    ? autoCount : manualCount;

            queued.put(projectId, new QueuedNotify(projectId, workspaceId, effectiveCursor,
                    effectiveCount, now, manualPending, manualCursor, manualCount,
                    autoPending, autoCursor, autoCount));
            int max = properties.getMaxQueuedPerDevice();
            while (queued.size() > max) {
                Integer oldest = queued.keySet().iterator().next();
                queued.remove(oldest);
                log.info("SYNC_QUEUE_EVICTED deviceId={} projectId={} max={}", deviceId, oldest, max);
            }
            return queued.size();
        }
    }

    private void removeQueued(String deviceId, int projectId) {
        LinkedHashMap<Integer, QueuedNotify> queued = queues.get(deviceId);
        if (queued == null) {
            return;
        }
        synchronized (queued) {
            queued.remove(projectId);
            if (queued.isEmpty()) {
                queues.remove(deviceId);
            }
        }
    }

    private boolean isEffective(QueuedNotify item) {
        if (item == null) {
            return false;
        }
        if (item.manualPending()) {
            return true;
        }
        return item.autoPending() && autoSyncEnabledChecker.test(item.projectId());
    }

    @Scheduled(fixedDelayString = "${labex-agent.sync.trigger.queue-cleanup-interval-ms:300000}")
    public void purgeExpired() {
        Instant cutoff = Instant.now().minus(properties.getOfflineQueueTtl());
        for (Map.Entry<String, LinkedHashMap<Integer, QueuedNotify>> entry : queues.entrySet()) {
            LinkedHashMap<Integer, QueuedNotify> queued = entry.getValue();
            synchronized (queued) {
                queued.entrySet().removeIf(item -> {
                    if (item.getValue().queuedAt().isBefore(cutoff)) {
                        log.info("SYNC_QUEUE_EXPIRED deviceId={} projectId={} queuedAt={}",
                                entry.getKey(), item.getKey(), item.getValue().queuedAt());
                        return true;
                    }
                    return false;
                });
            }
            if (queued.isEmpty()) {
                queues.remove(entry.getKey());
            }
        }
    }

    private static String triggerLabel(TriggerSource source) {
        return source == TriggerSource.AUTO ? "auto" : "manual";
    }

    private static String idempotencyKey(String deviceId, int projectId, long latestCursor) {
        return "notify:" + deviceId + ":" + projectId + ":" + latestCursor;
    }
}
