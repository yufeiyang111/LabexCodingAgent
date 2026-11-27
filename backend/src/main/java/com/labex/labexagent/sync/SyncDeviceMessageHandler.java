package com.labex.labexagent.sync;

import com.fasterxml.jackson.databind.JsonNode;
import com.labex.entity.AgentDevice;
import com.labex.labexagent.device.DeviceMessageListener;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.lang.Nullable;
import org.springframework.stereotype.Component;

/**
 * 处理 daemon 在设备通道上发来的同步消息（协议 §4.3）。
 *
 * <p>三条消息，一条链：
 *
 * <pre>
 * sync.notify  ──→ daemon
 *                     ↓ sync.pull{from_cursor}
 * sync.batch / .chunk ──→ daemon
 *                     ↓ sync.applied{applied_cursor}
 * </pre>
 *
 * <h2>为什么 from_cursor 由 daemon 给、而不是云端记住</h2>
 *
 * <p>云端记住自己的 {@code applied_cursor} 只能证明"我发过什么"，不能证明
 * "daemon 写成功了什么"。两者在网络抖动后会分叉，而以云端为准会让用户
 * 看到"已同步"但本地缺文件——这是最难排查的一类故障。
 * daemon 的 journal 是唯一事实，所以游标必须由它报回来。
 *
 * <h2>本类不做写盘</h2>
 *
 * <p>它只负责"把该发什么发出去"与"记下回报"。写盘在 daemon 侧，
 * 冲突判定也在 daemon 侧（它才看得见本地文件）。
 */
@Component
public class SyncDeviceMessageHandler implements DeviceMessageListener {

    private static final Logger log = LoggerFactory.getLogger(SyncDeviceMessageHandler.class);

    private final SyncWorkspaceService workspaceService;
    private final SyncDeliveryService deliveryService;
    private final SyncBatchSender batchSender;
    private final SyncSessionRegistry sessions;
    private final SyncTransportProperties transportProperties;
    private final SyncAutoTriggerService autoTriggerService;

    public SyncDeviceMessageHandler(SyncWorkspaceService workspaceService,
                                    SyncDeliveryService deliveryService,
                                    SyncBatchSender batchSender,
                                    SyncSessionRegistry sessions,
                                    SyncTransportProperties transportProperties) {
        this(workspaceService, deliveryService, batchSender, sessions, transportProperties, null);
    }

    @Autowired
    public SyncDeviceMessageHandler(SyncWorkspaceService workspaceService,
                                    SyncDeliveryService deliveryService,
                                    SyncBatchSender batchSender,
                                    SyncSessionRegistry sessions,
                                    SyncTransportProperties transportProperties,
                                    @Nullable SyncAutoTriggerService autoTriggerService) {
        this.workspaceService = workspaceService;
        this.deliveryService = deliveryService;
        this.batchSender = batchSender;
        this.sessions = sessions;
        this.transportProperties = transportProperties;
        this.autoTriggerService = autoTriggerService;
    }

    @Override
    public boolean supports(String type) {
        return "sync.pull".equals(type) || "sync.applied".equals(type)
                || "sync.batch.ack".equals(type) || "sync.batch.complete".equals(type)
                || "sync.conflict".equals(type) || "sync.progress".equals(type)
                || "sync.failed".equals(type);
    }

    @Override
    public void onMessage(String deviceId, String type, JsonNode payload) {
        switch (type) {
            case "sync.pull" -> handlePull(deviceId, payload);
            case "sync.applied" -> handleApplied(deviceId, payload);
            case "sync.batch.ack" -> handleBatchAck(deviceId, payload);
            case "sync.batch.complete" -> handleBatchComplete(deviceId, payload);
            case "sync.conflict" -> handleConflict(deviceId, payload);
            case "sync.progress" -> handleProgress(deviceId, payload);
            case "sync.failed" -> handleFailed(deviceId, payload);
            default -> throw new IllegalArgumentException("未处理的同步消息 " + type);
        }
    }

    /**
     * {@code sync.progress}：进度快照进会话，不落库（D-06）。
     *
     * <p>网页通过 {@code GET /sync/{ws}/status} 轮询拿到它。daemon 侧已限流到
     * ≤ 4 条/秒，这里不再限：会话写入是一次内存操作，重复限流只会让
     * "进度停在哪"取决于两端的时钟。
     */
    private void handleProgress(String deviceId, JsonNode payload) {
        String workspaceId = textOf(payload, "workspace_id");
        if (workspaceId == null) {
            throw new IllegalArgumentException("sync.progress 缺少 workspace_id");
        }
        AgentDevice device = requireDevice(deviceId);
        int projectId = workspaceService.requireOwnedProject(device.getUserId(), workspaceId);
        SyncSession session = sessions.find(deviceId, projectId);
        if (session == null) {
            // daemon 自行对账（重连后主动 pull）时可能还没有会话：建一个，
            // 否则网页在这次同步里只会看到 idle。
            session = sessions.begin(deviceId, projectId,
                    workspaceService.latestCursor(device.getUserId(), projectId)).session();
        }
        session.recordProgress(payload.path("applied").asInt(0), payload.path("total").asInt(0),
                textOf(payload, "current_path"), textOf(payload, "phase"));
    }

    /**
     * {@code sync.pull}：daemon 按自己的游标要下一批。
     *
     * <p>响应就是一次下发（单帧 / 分片 / 票据）。没有新内容时仍然回一条
     * 空的单帧载具，而不是"什么都不发"——daemon 在等一个明确的答复，
     * 静默会让它一直挂着这次同步。
     */
    private void handlePull(String deviceId, JsonNode payload) {
        String workspaceId = textOf(payload, "workspace_id");
        long fromCursor = payload.path("from_cursor").asLong(0L);
        Integer limit = payload.path("limit").isNumber() ? payload.path("limit").asInt() : null;
        // 尾巴扫描的续拉点由 daemon 回传：它是本地 journal 里记的值，
        // 云端不保存（云端只知道"发过什么"，不知道"写成功了什么"）。
        // 首次同步时为空，此时不扫尾巴——游标为 0，没有"游标之内"的行。
        String tailUpdateTime = textOf(payload, "tail_update_time");
        String tailChangeId = textOf(payload, "tail_change_id");
        String trigger = textOf(payload, "trigger");
        if (workspaceId == null) {
            throw new IllegalArgumentException("sync.pull 缺少 workspace_id");
        }
        AgentDevice device = requireDevice(deviceId);
        int projectId = workspaceService.requireOwnedProject(device.getUserId(), workspaceId);

        if ("auto".equalsIgnoreCase(trigger)
                && autoTriggerService != null
                && !autoTriggerService.isAutoSyncEnabled(projectId)) {
            log.info("SYNC_STALE_AUTO_NOTIFY_IGNORED deviceId={} projectId={} fromCursor={}",
                    deviceId, projectId, fromCursor);
            SyncDeliveryService.Delivery empty = deliveryService.emptyDelivery(
                    projectId, workspaceId, fromCursor, tailUpdateTime, tailChangeId);
            batchSender.deliver(deviceId, workspaceId, empty, "");
            return;
        }

        SyncSessionRegistry.BeginResult begun = sessions.begin(deviceId, projectId,
                workspaceService.latestCursor(device.getUserId(), projectId));
        SyncSession session = begun.session();
        if ("manual".equalsIgnoreCase(trigger)) {
            session.markAutoTriggered(false);
        } else if ("auto".equalsIgnoreCase(trigger)) {
            session.markAutoTriggered(true);
        } else if (begun.created() && autoTriggerService != null && autoTriggerService.isAutoSyncEnabled(projectId)) {
            session.markAutoTriggered(true);
        }
        session.markPulling(workspaceService.latestCursor(device.getUserId(), projectId));
        workspaceService.markPulled(deviceId, projectId);

        SyncDeliveryService.Delivery delivery = deliveryService.prepare(
                device.getUserId(), projectId, workspaceId, fromCursor, tailUpdateTime,
                tailChangeId, limit);
        session.markDelivering(delivery);

        boolean sent = batchSender.deliver(deviceId, workspaceId, delivery, baseUrlFor(session));
        if (!sent) {
            sessions.failSession(session, "下发失败：设备连接不可写");
            throw new IllegalStateException("sync.batch 下发失败");
        }
        log.info("SYNC_PULL_SERVED deviceId={} projectId={} fromCursor={} channel={} bytes={} files={}",
                deviceId, projectId, fromCursor, delivery.channel(),
                delivery.payloadBytes(), delivery.fileCount());
    }

    /**
     * 签票用的对外根地址。
     *
     * <p>优先用触发这次同步的请求推导出的地址（它一定与用户实际访问的入口一致）；
     * 没有触发请求时（daemon 重连后自行对账）退到配置项；两者都没有则返回空串，
     * 由签票方拼出一个只有本机能连的 URL——那种情况下报错会指向"票据地址不可达"，
     * 比悄悄签一个错地址更容易排查。
     */
    private String baseUrlFor(SyncSession session) {
        String fromRequest = session.baseUrl();
        if (fromRequest != null && !fromRequest.isBlank()) {
            return fromRequest;
        }
        String configured = transportProperties.getPublicBaseUrl();
        return configured == null ? "" : configured;
    }

    /**
     * {@code sync.applied}：daemon 回报已应用游标。
     *
     * <p>这是 barrier 的另一端（协议 §4.3）：云端据此判定"已下发游标 ≤ 已应用游标"后，
     * 才允许下发依赖新代码的命令。游标只增不减，重复投递旧值不会让进度倒退。
     */
    private void handleApplied(String deviceId, JsonNode payload) {
        String workspaceId = textOf(payload, "workspace_id");
        long appliedCursor = payload.path("applied_cursor").asLong(0L);
        int conflicts = payload.path("conflicts").isArray() ? payload.path("conflicts").size()
                : payload.path("conflict_count").asInt(0);
        int skipped = payload.path("skipped").isArray() ? payload.path("skipped").size() : 0;
        if (workspaceId == null) {
            throw new IllegalArgumentException("sync.applied 缺少 workspace_id");
        }
        AgentDevice device = requireDevice(deviceId);
        int projectId = workspaceService.requireOwnedProject(device.getUserId(), workspaceId);
        workspaceService.recordApplied(deviceId, projectId, appliedCursor, conflicts);
        SyncSession session = sessions.find(deviceId, projectId);
        boolean wasAutoSession = session != null && session.isAutoTriggered();
        if (session != null) {
            session.markApplied(appliedCursor, conflicts, skipped);
        }
        if (autoTriggerService != null) {
            long latestCursor = workspaceService.latestCursor(device.getUserId(), projectId);
            autoTriggerService.onSyncApplied(device.getUserId(), projectId, appliedCursor, latestCursor, wasAutoSession);
        }
        log.info("SYNC_APPLIED deviceId={} projectId={} appliedCursor={} conflicts={}",
                deviceId, projectId, appliedCursor, conflicts);
    }

    /**
     * {@code sync.batch.ack}：收片回报，缺片只重发缺失的 seq。
     *
     * <p>没有这条路径时，一次丢片会让 daemon 等到超时后整批重来；
     * 4 MB 批次要多传几十 MB，而缺片通常只有一两片。
     */
    private void handleBatchAck(String deviceId, JsonNode payload) {
        String batchId = textOf(payload, "batch_id");
        if (batchId == null) {
            throw new IllegalArgumentException("sync.batch.ack 缺少 batch_id");
        }
        java.util.List<Integer> missing = new java.util.ArrayList<>();
        for (JsonNode seq : payload.path("missing_seqs")) {
            missing.add(seq.asInt());
        }
        if (missing.isEmpty()) {
            return;
        }
        SyncSession session = findSessionOfBatch(deviceId, batchId);
        if (session == null) {
            log.info("SYNC_CHUNK_ACK_UNKNOWN_BATCH deviceId={} batchId={}", deviceId, batchId);
            return;
        }
        boolean ok = batchSender.resend(deviceId, batchId, missing, session.chunks());
        log.info("SYNC_CHUNK_RESENT deviceId={} batchId={} count={} ok={}",
                deviceId, batchId, missing.size(), ok);
    }

    /**
     * {@code sync.batch.complete}：daemon 收齐整包且哈希校验通过，即将进入写盘（协议 §4.3）。
     *
     * <p>把"收到且校验通过"与"应用完成"拆开：若后续写盘失败，云端能明确区分
     * "传输尚未完成"与"已收齐待应用"。
     */
    private void handleBatchComplete(String deviceId, JsonNode payload) {
        String workspaceId = textOf(payload, "workspace_id");
        String batchId = textOf(payload, "batch_id");
        String packageHash = textOf(payload, "package_hash");
        if (workspaceId == null) {
            throw new IllegalArgumentException("sync.batch.complete 缺少 workspace_id");
        }
        if (batchId == null) {
            throw new IllegalArgumentException("sync.batch.complete 缺少 batch_id");
        }
        if (packageHash == null) {
            throw new IllegalArgumentException("sync.batch.complete 缺少 package_hash");
        }
        AgentDevice device = requireDevice(deviceId);
        int projectId = workspaceService.requireOwnedProject(device.getUserId(), workspaceId);
        SyncSession session = sessions.find(deviceId, projectId);
        if (session != null) {
            String expectedHash = session.packageHash();
            if (expectedHash != null && !expectedHash.isBlank()
                    && !expectedHash.equalsIgnoreCase(packageHash)) {
                sessions.failSession(session, "整包哈希校验不符");
                throw new IllegalArgumentException("sync.batch.complete package_hash 不匹配");
            }
            session.markBatchComplete(batchId, packageHash);
        }
        log.info("SYNC_BATCH_COMPLETE deviceId={} projectId={} batchId={} packageHash={}",
                deviceId, projectId, batchId, packageHash);
    }

    /**
     * {@code sync.conflict}：daemon 判定本地文件被改过，拒绝写入。
     *
     * <p>云端不在这里做任何决定——冲突处理策略在 daemon 侧（strict/skip/overwrite），
     * 云端只累计次数供 UI 提示。让它参与决策会把"本地文件真实状态"这个
     * 只有 daemon 才知道的事实复制到云端。
     */
    private void handleConflict(String deviceId, JsonNode payload) {
        String workspaceId = textOf(payload, "workspace_id");
        String path = textOf(payload, "path");
        String reason = textOf(payload, "reason");
        if (workspaceId == null) {
            throw new IllegalArgumentException("sync.conflict 缺少 workspace_id");
        }
        AgentDevice device = requireDevice(deviceId);
        int projectId = workspaceService.requireOwnedProject(device.getUserId(), workspaceId);
        SyncSession session = sessions.find(deviceId, projectId);
        if (session != null) {
            session.recordConflict();
        }
        log.info("SYNC_CONFLICT deviceId={} projectId={} path={} reason={}", deviceId, projectId, path, reason);
    }

    /** {@code sync.failed}：daemon 回报本次同步无法完成（如本地目录未绑定或写盘出错）。 */
    private void handleFailed(String deviceId, JsonNode payload) {
        String workspaceId = textOf(payload, "workspace_id");
        String reason = textOf(payload, "reason");
        String trigger = textOf(payload, "trigger");
        if (workspaceId == null) {
            throw new IllegalArgumentException("sync.failed 缺少 workspace_id");
        }
        AgentDevice device = requireDevice(deviceId);
        int projectId = workspaceService.requireOwnedProject(device.getUserId(), workspaceId);
        String cleanReason = reason == null ? "桌面端同步写盘失败" : reason;
        SyncSession session = sessions.find(deviceId, projectId);
        if (session == null || session.isTerminalPhase()) {
            boolean autoTriggered = "auto".equalsIgnoreCase(trigger)
                    || (trigger == null && autoTriggerService != null && autoTriggerService.isAutoSyncEnabled(projectId));
            long latestCursor = workspaceService.latestCursor(device.getUserId(), projectId);
            sessions.recordExplicitFailure(deviceId, projectId, latestCursor, autoTriggered, cleanReason);
        } else {
            if ("manual".equalsIgnoreCase(trigger)) {
                session.markAutoTriggered(false);
            } else if ("auto".equalsIgnoreCase(trigger)) {
                session.markAutoTriggered(true);
            }
            sessions.failSession(session, cleanReason);
        }
        log.warn("SYNC_FAILED_REPORTED deviceId={} projectId={} reason={}", deviceId, projectId, cleanReason);
    }

    private SyncSession findSessionOfBatch(String deviceId, String batchId) {
        // 会话按 (device, project) 索引，而 ack 只带 batch_id。当前 daemon 一次只同步
        // 一个 workspace，所以按 device 找到唯一活动会话即可；batch_id 仍会再校验一次。
        return sessions.findByDevice(deviceId).stream()
                .filter(session -> batchId.equals(session.batchId()))
                .findFirst()
                .orElse(null);
    }

    private AgentDevice requireDevice(String deviceId) {
        AgentDevice device = workspaceService.findDevice(deviceId);
        if (device == null) {
            throw new IllegalArgumentException("设备不存在：" + deviceId);
        }
        return device;
    }

    private static String textOf(JsonNode node, String field) {
        JsonNode value = node == null ? null : node.get(field);
        if (value == null || value.isNull()) {
            return null;
        }
        String text = value.asText();
        return text == null || text.isBlank() ? null : text;
    }
}
