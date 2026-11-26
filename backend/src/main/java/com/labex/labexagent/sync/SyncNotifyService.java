package com.labex.labexagent.sync;

import com.labex.labexagent.device.DeviceMessageSender;
import com.labex.labexagent.device.DevicePendingNotifier;
import java.time.Instant;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.scheduling.annotation.Scheduled;
import org.springframework.stereotype.Service;

/**
 * {@code sync.notify} 的投递与离线排队（FR-T-01、FR-T-05、design §6.2）。
 *
 * <h2>只投递通知，不投递内容</h2>
 *
 * <p>{@code sync.notify} 只带 {@code workspace_id} 与 {@code latest_cursor}。
 * 内容必须由 daemon 自己 {@code sync.pull} 换回来，因为：
 * <ul>
 *   <li>载荷可能几 MB，塞进通知会让"通知"变成"传输"，重连后整包重发；</li>
 *   <li>daemon 的游标只有 daemon 知道（它可能已经同步过），云端下发的内容
 *       未必是它缺的那段；</li>
 *   <li>通知丢失只影响"这次没触发"，daemon 下次连上仍会按游标对账。</li>
 * </ul>
 *
 * <h2>离线队列按 project 去重</h2>
 *
 * <p>同一 workspace 排队十次与排队一次的结果完全相同（daemon 上线后按游标拉取）。
 * 按 project 保存"最新一条"既满足 FR-T-05 的"上线后自动完成"，又不会让
 * 用户连点把队列撑爆。
 *
 * <h2>为什么不落库</h2>
 *
 * <p>队列是瞬时投递状态，不是同步进度。真正的进度在
 * {@code t_agent_device_sync_cursor.applied_cursor}；进程重启后 daemon 重连
 * 会走一次全量对账（按游标拉取），不依赖队列内容（design §6.2）。
 */
@Service
public class SyncNotifyService implements DevicePendingNotifier {

    private static final Logger log = LoggerFactory.getLogger(SyncNotifyService.class);

    /** 一次通知的投递结果。{@code queued=true} 时 UI 必须显示"已排队"而不是"已完成"（FR-D-03）。 */
    public record NotifyOutcome(boolean delivered, boolean queued, int queueDepth, String reason) {
    }

    /** 排队中的一条通知。 */
    public record QueuedNotify(int projectId, String workspaceId, long latestCursor,
                               long changeSetCount, Instant queuedAt) {
    }

    private final DeviceMessageSender sender;
    private final SyncTriggerProperties properties;
    /** deviceId → (projectId → 最新一条排队通知)。value 按插入顺序迭代，便于按 TTL 清理。 */
    private final Map<String, LinkedHashMap<Integer, QueuedNotify>> queues = new ConcurrentHashMap<>();

    public SyncNotifyService(DeviceMessageSender sender, SyncTriggerProperties properties) {
        this.sender = sender;
        this.properties = properties;
    }

    /**
     * 投递一次 {@code sync.notify}。
     *
     * <p>在线但写失败也走排队：写失败说明连接正在断，而 daemon 重连后
     * 会读到队列。直接返回"已投递"会让这次同步消失得无影无踪。
     */
    public NotifyOutcome notify(String deviceId, int projectId, String workspaceId,
                                long latestCursor, long changeSetCount) {
        boolean sent = sender.sendToDevice(deviceId, "sync.notify",
                idempotencyKey(deviceId, projectId, latestCursor),
                Map.of("workspace_id", workspaceId,
                        "latest_cursor", latestCursor,
                        "changeset_count", changeSetCount));
        if (sent) {
            // 投递成功说明设备已在线，把该 workspace 之前的排队项撤掉：
            // 这次通知携带的游标一定不比排队项旧（latestCursor 只增不减）。
            removeQueued(deviceId, projectId);
            log.info("SYNC_NOTIFY_DELIVERED deviceId={} projectId={} latestCursor={}",
                    deviceId, projectId, latestCursor);
            return new NotifyOutcome(true, false, queueDepth(deviceId), null);
        }
        int depth = enqueue(deviceId, projectId, workspaceId, latestCursor, changeSetCount);
        log.info("SYNC_NOTIFY_QUEUED deviceId={} projectId={} latestCursor={} depth={}",
                deviceId, projectId, latestCursor, depth);
        return new NotifyOutcome(false, true, depth, "device offline");
    }

    /**
     * 设备上线时取走它全部排队通知。
     *
     * <p>在 {@code auth.hello_ack} 发送之后调用：此刻连接已可写，
     * 通知能真正送达；而 hello_ack 里的 {@code pending_counts} 已经告诉
     * daemon "有 N 条待办"，即使这几条通知也丢了，daemon 仍会主动对账。
     */
    public List<QueuedNotify> drain(String deviceId) {
        LinkedHashMap<Integer, QueuedNotify> queued = queues.remove(deviceId);
        if (queued == null || queued.isEmpty()) {
            return List.of();
        }
        List<QueuedNotify> drained = new ArrayList<>(queued.values());
        log.info("SYNC_QUEUE_DRAINED deviceId={} count={}", deviceId, drained.size());
        return drained;
    }

    /** 待办条数，用于 {@code auth.hello_ack.pending_counts}。 */
    @Override
    public int pendingCount(String deviceId) {
        return queueDepth(deviceId);
    }

    /**
     * 补发离线期间积压的通知。
     *
     * <p>发失败就不再重排：这条消息已经从队列里取走，重新入队会把它挪到队尾，
     * 而连接刚建立就写失败意味着连接正在断——下一轮重连的 hello_ack 会带着
     * 新的 pending_counts，届时 daemon 仍会主动对账。
     */
    @Override
    public int flush(String deviceId) {
        int sent = 0;
        for (QueuedNotify notify : drain(deviceId)) {
            boolean ok = sender.sendToDevice(deviceId, "sync.notify",
                    idempotencyKey(deviceId, notify.projectId(), notify.latestCursor()),
                    Map.of("workspace_id", notify.workspaceId(),
                            "latest_cursor", notify.latestCursor(),
                            "changeset_count", notify.changeSetCount()));
            if (ok) {
                sent++;
            } else {
                log.info("SYNC_QUEUE_FLUSH_FAILED deviceId={} projectId={}", deviceId, notify.projectId());
            }
        }
        return sent;
    }

    /** 待办条数。 */
    public int queueDepth(String deviceId) {
        LinkedHashMap<Integer, QueuedNotify> queued = queues.get(deviceId);
        return queued == null ? 0 : queued.size();
    }

    /**
     * 入队（覆盖同一 project 的旧条目）。
     *
     * <p>超过 {@code maxQueuedPerDevice} 时淘汰最旧的：用户真正的诉求是
     * "我点过同步的那些项目"，淘汰最久的比拒绝新的更符合直觉。
     */
    private int enqueue(String deviceId, int projectId, String workspaceId,
                        long latestCursor, long changeSetCount) {
        LinkedHashMap<Integer, QueuedNotify> queued =
                queues.computeIfAbsent(deviceId, ignored -> new LinkedHashMap<>());
        synchronized (queued) {
            queued.remove(projectId);
            queued.put(projectId, new QueuedNotify(projectId, workspaceId, latestCursor,
                    changeSetCount, Instant.now()));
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

    /**
     * 清理过期队列项（FR-T-05：TTL 默认 7 天，过期丢弃并记录）。
     *
     * <p>丢弃是安全的：daemon 上线后按自己的游标对账，队列只影响"是否立刻触发"，
     * 不影响"最终是否同步"。
     */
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

    /**
     * 幂等键。
     *
     * <p>同一设备、同一 workspace、同一游标的重复触发必须被识别为同一次通知：
     * 用户连点五次同步时，daemon 收到五条内容相同的 notify 只会拉一次
     * （它的 {@code from_cursor} 在第一次之后就不变了），但日志与监控会显示成五次同步。
     */
    private static String idempotencyKey(String deviceId, int projectId, long latestCursor) {
        return "notify:" + deviceId + ":" + projectId + ":" + latestCursor;
    }
}
