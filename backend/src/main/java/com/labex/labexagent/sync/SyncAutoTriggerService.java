package com.labex.labexagent.sync;

import com.baomidou.mybatisplus.core.conditions.update.UpdateWrapper;
import com.labex.entity.AgentDevice;
import com.labex.entity.AgentProjectSyncSetting;
import com.labex.labexagent.device.AgentDeviceService;
import com.labex.labexagent.device.DevicePendingNotifier;
import com.labex.mapper.AgentProjectSyncSettingMapper;
import java.time.LocalDateTime;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.ConcurrentHashMap;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.dao.DuplicateKeyException;
import org.springframework.lang.Nullable;
import org.springframework.stereotype.Service;
import org.springframework.transaction.support.TransactionSynchronization;
import org.springframework.transaction.support.TransactionSynchronizationManager;

/**
 * 项目自动同步（L2）状态管理与变更触发器（FR-T-04）。
 *
 * <h2>失败计数与恢复语义</h2>
 * <ul>
 *   <li><b>只按自动触发结果计数</b>：{@code sync.failed}、{@code applyTimeout} 超时、或 L2 触发时无已确认设备，均增加 {@code consecutive_failures}。</li>
 *   <li><b>自动成功清零</b>：仅 {@code autoTriggered=true} 的同步会话完成 {@code sync.applied} 后，清零 {@code consecutive_failures} 并清除临时失败原因。</li>
 *   <li><b>离线排队不算失败</b>：设备离线仅进入 {@link DevicePendingNotifier}，不建活动会话，不计入失败。</li>
 *   <li><b>手动同步不影响计数</b>：用户手点「同步到本地」无论成败都不改动 {@code consecutive_failures}。</li>
 * </ul>
 */
@Service
public class SyncAutoTriggerService {

    private static final Logger log = LoggerFactory.getLogger(SyncAutoTriggerService.class);

    public static final String TIER_L1 = "L1";
    public static final String TIER_L2 = "L2";
    private static final int MAX_ERROR_LENGTH = 500;
    private static final Object TX_DEDUP_RESOURCE_KEY = new Object();

    /** 对外返回的档位与降级快照。 */
    public record SettingSnapshot(
            int projectId,
            String syncTier,
            boolean autoSyncEnabled,
            boolean downgraded,
            int consecutiveFailures,
            int maxConsecutiveFailures,
            String lastAutoSyncError,
            LocalDateTime downgradedAt,
            String targetDeviceId
    ) {
        /** 兼容既有调用点：未携带目标设备时按"未指定"处理。 */
        public SettingSnapshot(int projectId, String syncTier, boolean autoSyncEnabled, boolean downgraded,
                               int consecutiveFailures, int maxConsecutiveFailures,
                               String lastAutoSyncError, LocalDateTime downgradedAt) {
            this(projectId, syncTier, autoSyncEnabled, downgraded, consecutiveFailures,
                    maxConsecutiveFailures, lastAutoSyncError, downgradedAt, null);
        }
    }

    private final AgentProjectSyncSettingMapper settingMapper;
    private final SyncWorkspaceService workspaceService;
    private final DevicePendingNotifier pendingNotifier;
    private final SyncSessionRegistry sessionRegistry;
    private final SyncTriggerProperties properties;
    private final AgentDeviceService deviceService;
    private final ConcurrentHashMap<Integer, Object> projectLocks = new ConcurrentHashMap<>();

    public SyncAutoTriggerService(AgentProjectSyncSettingMapper settingMapper,
                                  SyncWorkspaceService workspaceService,
                                  DevicePendingNotifier pendingNotifier,
                                  SyncSessionRegistry sessionRegistry,
                                  SyncTriggerProperties properties) {
        this(settingMapper, workspaceService, pendingNotifier, sessionRegistry, properties, null);
    }

    /**
     * @param deviceService 用于校验显式目标设备是否为本用户已确认设备。可为 null：
     *                      无设备校验上下文时（纯设置读取测试）跳过归属校验。
     */
    @Autowired
    public SyncAutoTriggerService(AgentProjectSyncSettingMapper settingMapper,
                                  SyncWorkspaceService workspaceService,
                                  DevicePendingNotifier pendingNotifier,
                                  SyncSessionRegistry sessionRegistry,
                                  SyncTriggerProperties properties,
                                  @Nullable AgentDeviceService deviceService) {
        this.settingMapper = settingMapper;
        this.workspaceService = workspaceService;
        this.pendingNotifier = pendingNotifier;
        this.sessionRegistry = sessionRegistry;
        this.properties = properties;
        this.deviceService = deviceService;
        if (this.sessionRegistry != null) {
            this.sessionRegistry.registerFailureListener(this::onSessionFailed);
        }
        if (this.pendingNotifier instanceof SyncNotifyService syncNotifyService) {
            syncNotifyService.registerAutoSyncChecker(this::isAutoSyncEnabled);
        }
    }

    /** 查询某项目的自动同步设置（含用户归属校验）。 */
    public SettingSnapshot getSetting(Integer userId, int projectId) {
        workspaceService.requireOwnedProject(userId, String.valueOf(projectId));
        return findSetting(projectId);
    }

    /** 读取项目档位快照；未建行时默认为 L1 手动。 */
    public SettingSnapshot findSetting(int projectId) {
        AgentProjectSyncSetting row = settingMapper.selectById(projectId);
        int maxFailures = properties.getAutoSyncMaxConsecutiveFailures();
        if (row == null) {
            return new SettingSnapshot(projectId, TIER_L1, false, false, 0, maxFailures, null, null, null);
        }
        String tier = normalizeTierOrDefault(row.getSyncTier());
        int failures = row.getConsecutiveFailures() == null ? 0 : Math.max(0, row.getConsecutiveFailures());
        boolean downgraded = TIER_L1.equals(tier)
                && row.getDowngradedAt() != null
                && row.getLastAutoSyncError() != null
                && !row.getLastAutoSyncError().isBlank();
        return new SettingSnapshot(projectId, tier, TIER_L2.equals(tier), downgraded,
                failures, maxFailures, row.getLastAutoSyncError(), row.getDowngradedAt(),
                blankToNull(row.getTargetDeviceId()));
    }

    public boolean isAutoSyncEnabled(int projectId) {
        AgentProjectSyncSetting row = settingMapper.selectById(projectId);
        return row != null && TIER_L2.equalsIgnoreCase(row.getSyncTier());
    }

    /** 切换项目同步档位（L1/L2）：关闭 L2 时仅撤销离线自动排队，绝不误删手动请求。 */
    public SettingSnapshot updateSetting(Integer userId, int projectId, String targetTier) {
        workspaceService.requireOwnedProject(userId, String.valueOf(projectId));
        String normalized = normalizeTierStrict(targetTier);
        synchronized (lockFor(projectId)) {
            LocalDateTime now = LocalDateTime.now();
            upsert(projectId,
                    wrapper -> wrapper
                            .set("user_id", userId)
                            .set("sync_tier", normalized)
                            .set("consecutive_failures", 0)
                            .set("last_auto_sync_error", null)
                            .set("downgraded_at", null)
                            .set("updated_at", now),
                    () -> {
                        AgentProjectSyncSetting row = new AgentProjectSyncSetting();
                        row.setProjectId(projectId);
                        row.setUserId(userId);
                        row.setSyncTier(normalized);
                        row.setConsecutiveFailures(0);
                        row.setLastAutoSyncError(null);
                        row.setDowngradedAt(null);
                        row.setUpdatedAt(now);
                        return row;
                    });
            if (TIER_L1.equals(normalized)) {
                int cancelledAuto = pendingNotifier.cancelQueuedAutoForProject(projectId);
                log.info("SYNC_AUTO_DISABLED projectId={} userId={} cancelledAutoQueued={}",
                        projectId, userId, cancelledAuto);
            } else {
                log.info("SYNC_AUTO_ENABLED projectId={} userId={}", projectId, userId);
            }
            if (sessionRegistry != null) {
                sessionRegistry.clearAutoFailureStatus(projectId);
            }
            return findSetting(projectId);
        }
    }

    /**
     * 设置/清除该 workspace 的显式目标设备（FR-T-09「切换活跃设备需显式操作」）。
     *
     * <p>{@code deviceId} 为空表示清除选择，回到自动解析。非空时必须是当前用户
     * **已确认（active）** 的设备——否则用户能选到别人的或未确认的设备。
     * 这里只写设置行，不改游标、不触发同步：选择与投递是两个动作。
     */
    public SettingSnapshot updateTargetDevice(Integer userId, int projectId, String deviceId) {
        workspaceService.requireOwnedProject(userId, String.valueOf(projectId));
        String normalized = blankToNull(deviceId);
        if (normalized != null) {
            if (deviceService == null) {
                throw new IllegalArgumentException("设备服务不可用，无法校验目标设备");
            }
            boolean owned = deviceService.listByUser(userId).stream()
                    .anyMatch(device -> normalized.equals(device.getDeviceId())
                            && AgentDeviceService.STATUS_ACTIVE.equals(device.getStatus()));
            if (!owned) {
                throw new IllegalArgumentException("目标设备不存在或尚未确认：" + normalized);
            }
        }
        synchronized (lockFor(projectId)) {
            LocalDateTime now = LocalDateTime.now();
            upsert(projectId,
                    wrapper -> wrapper
                            .set("user_id", userId)
                            .set("target_device_id", normalized)
                            .set("updated_at", now),
                    () -> {
                        AgentProjectSyncSetting row = new AgentProjectSyncSetting();
                        row.setProjectId(projectId);
                        row.setUserId(userId);
                        row.setSyncTier(TIER_L1);
                        row.setConsecutiveFailures(0);
                        row.setTargetDeviceId(normalized);
                        row.setUpdatedAt(now);
                        return row;
                    });
            log.info("SYNC_TARGET_DEVICE_SET projectId={} userId={} deviceId={}",
                    projectId, userId, normalized);
            return findSetting(projectId);
        }
    }

    private static String blankToNull(String value) {
        if (value == null) {
            return null;
        }
        String trimmed = value.trim();
        return trimmed.isEmpty() ? null : trimmed;
    }

    /** Agent change-set 落库完成后回调：活动事务内严格等 afterCommit 且按项目去重，回滚跳过。 */
    public void onChangeSetCommitted(Integer userId, int projectId) {
        if (TransactionSynchronizationManager.isSynchronizationActive()
                && TransactionSynchronizationManager.isActualTransactionActive()) {
            @SuppressWarnings("unchecked")
            Set<Integer> registered = (Set<Integer>) TransactionSynchronizationManager.getResource(TX_DEDUP_RESOURCE_KEY);
            if (registered == null) {
                registered = new HashSet<>();
                TransactionSynchronizationManager.bindResource(TX_DEDUP_RESOURCE_KEY, registered);
                final Set<Integer> holder = registered;
                TransactionSynchronizationManager.registerSynchronization(new TransactionSynchronization() {
                    @Override
                    public void afterCommit() {
                        for (Integer committedProjectId : holder) {
                            dispatchAutoSync(userId, committedProjectId);
                        }
                    }

                    @Override
                    public void afterCompletion(int status) {
                        if (TransactionSynchronizationManager.hasResource(TX_DEDUP_RESOURCE_KEY)) {
                            TransactionSynchronizationManager.unbindResource(TX_DEDUP_RESOURCE_KEY);
                        }
                    }
                });
            }
            registered.add(projectId);
            return;
        }
        dispatchAutoSync(userId, projectId);
    }

    /** 执行一次自动同步通知派发（无真实变更时不误发；离线进入自动队列）。 */
    public void dispatchAutoSync(Integer userId, int projectId) {
        AgentProjectSyncSetting row = settingMapper.selectById(projectId);
        if (row == null || !TIER_L2.equalsIgnoreCase(row.getSyncTier())) {
            return;
        }
        Integer ownerId = userId != null ? userId : row.getUserId();
        if (ownerId == null) {
            return;
        }
        long latestCursor = workspaceService.latestCursor(ownerId, projectId);
        if (latestCursor <= 0) {
            return;
        }

        AgentDevice device;
        try {
            device = workspaceService.resolveTargetDevice(ownerId, projectId);
        } catch (IllegalArgumentException noDevice) {
            log.warn("SYNC_AUTO_NO_DEVICE projectId={} reason={}", projectId, noDevice.getMessage());
            recordAutoSyncFailure(projectId, noDevice.getMessage(), null);
            return;
        }

        SyncWorkspaceService.CursorState cursor = workspaceService.cursorOf(device.getDeviceId(), projectId);
        long appliedCursor = cursor == null ? 0L : Math.min(cursor.appliedCursor(), latestCursor);
        long pending = workspaceService.countAfter(ownerId, projectId, appliedCursor);
        if (pending <= 0 || appliedCursor >= latestCursor) {
            log.debug("SYNC_AUTO_NO_PENDING_CHANGES projectId={} latestCursor={} appliedCursor={}",
                    projectId, latestCursor, appliedCursor);
            return;
        }
        String workspaceId = String.valueOf(projectId);

        if (!workspaceService.isOnline(device.getDeviceId())) {
            DevicePendingNotifier.SyncNotifyDispatch dispatch = pendingNotifier.dispatchSyncNotify(
                    device.getDeviceId(), projectId, workspaceId, latestCursor, pending,
                    DevicePendingNotifier.TriggerSource.AUTO);
            log.info("SYNC_AUTO_QUEUED_OFFLINE projectId={} deviceId={} latestCursor={} depth={}",
                    projectId, device.getDeviceId(), latestCursor, dispatch.queueDepth());
            return;
        }

        SyncSessionRegistry.BeginResult begun = sessionRegistry.beginAuto(
                device.getDeviceId(), projectId, latestCursor);
        if (!begun.created()) {
            log.debug("SYNC_AUTO_COALESCED projectId={} deviceId={} latestCursor={}",
                    projectId, device.getDeviceId(), latestCursor);
            return;
        }

        DevicePendingNotifier.SyncNotifyDispatch dispatch = pendingNotifier.dispatchSyncNotify(
                device.getDeviceId(), projectId, workspaceId, latestCursor, pending,
                DevicePendingNotifier.TriggerSource.AUTO);
        if (dispatch.queued()) {
            sessionRegistry.abandonUnstartedAutoSession(device.getDeviceId(), projectId, begun.session());
            log.info("SYNC_AUTO_FALLBACK_QUEUED projectId={} deviceId={} latestCursor={} depth={}",
                    projectId, device.getDeviceId(), latestCursor, dispatch.queueDepth());
            return;
        }
        log.info("SYNC_AUTO_NOTIFY_DELIVERED projectId={} deviceId={} latestCursor={} pending={}",
                projectId, device.getDeviceId(), latestCursor, pending);
    }

    /** 同步成功应用回调：仅自动同步会话成功才清零连续失败计数，手动同步不影响计数。 */
    public void onSyncApplied(Integer ownerId, int projectId, long appliedCursor, long latestCursor) {
        onSyncApplied(ownerId, projectId, appliedCursor, latestCursor, true);
    }

    public void onSyncApplied(Integer ownerId, int projectId, long appliedCursor, long latestCursor,
                              boolean autoTriggeredSession) {
        synchronized (lockFor(projectId)) {
            AgentProjectSyncSetting row = settingMapper.selectById(projectId);
            if (autoTriggeredSession && row != null
                    && ((row.getConsecutiveFailures() != null && row.getConsecutiveFailures() > 0)
                    || row.getLastAutoSyncError() != null
                    || row.getDowngradedAt() != null)) {
                settingMapper.update(null, new UpdateWrapper<AgentProjectSyncSetting>()
                        .eq("project_id", projectId)
                        .set("consecutive_failures", 0)
                        .set("last_auto_sync_error", null)
                        .set("downgraded_at", null)
                        .set("updated_at", LocalDateTime.now()));
            }
            if (row != null && TIER_L2.equalsIgnoreCase(row.getSyncTier()) && appliedCursor < latestCursor) {
                dispatchAutoSync(ownerId, projectId);
            }
        }
    }

    /** 会话进入 FAILED 终态时回调：仅对自动触发失败计数，达到阈值降级回 L1。 */
    public void onSessionFailed(SyncSession session, String reason) {
        if (session == null || !session.isAutoTriggered()) {
            return;
        }
        recordAutoSyncFailure(session.projectId(), reason, session);
    }

    private void recordAutoSyncFailure(int projectId, String rawReason, SyncSession session) {
        synchronized (lockFor(projectId)) {
            AgentProjectSyncSetting row = settingMapper.selectById(projectId);
            if (row == null || !TIER_L2.equalsIgnoreCase(row.getSyncTier())) {
                return;
            }
            int limit = properties.getAutoSyncMaxConsecutiveFailures();
            int current = row.getConsecutiveFailures() == null ? 0 : Math.max(0, row.getConsecutiveFailures());
            int failures = current + 1;
            String cleanReason = sanitizeReason(rawReason);
            LocalDateTime now = LocalDateTime.now();

            if (failures >= limit) {
                String downgradeMessage = truncate(
                        "自动同步连续失败 " + failures + " 次，已降级为手动模式：" + cleanReason);
                settingMapper.update(null, new UpdateWrapper<AgentProjectSyncSetting>()
                        .eq("project_id", projectId)
                        .set("sync_tier", TIER_L1)
                        .set("consecutive_failures", failures)
                        .set("last_auto_sync_error", downgradeMessage)
                        .set("downgraded_at", now)
                        .set("updated_at", now));
                int cancelledAuto = pendingNotifier.cancelQueuedAutoForProject(projectId);
                if (session != null) {
                    session.overrideError(downgradeMessage);
                }
                log.warn("SYNC_AUTO_DOWNGRADED_TO_L1 projectId={} failures={} limit={} cancelledAutoQueued={} reason={}",
                        projectId, failures, limit, cancelledAuto, cleanReason);
                return;
            }

            settingMapper.update(null, new UpdateWrapper<AgentProjectSyncSetting>()
                    .eq("project_id", projectId)
                    .set("consecutive_failures", failures)
                    .set("last_auto_sync_error", truncate(cleanReason))
                    .set("updated_at", now));
            log.warn("SYNC_AUTO_FAILURE_RECORDED projectId={} failures={} limit={} reason={}",
                    projectId, failures, limit, cleanReason);
        }
    }

    private void upsert(int projectId,
                        java.util.function.UnaryOperator<UpdateWrapper<AgentProjectSyncSetting>> updates,
                        java.util.function.Supplier<AgentProjectSyncSetting> factory) {
        UpdateWrapper<AgentProjectSyncSetting> wrapper = updates.apply(
                new UpdateWrapper<AgentProjectSyncSetting>().eq("project_id", projectId));
        if (settingMapper.update(null, wrapper) > 0) {
            return;
        }
        try {
            settingMapper.insert(factory.get());
        } catch (DuplicateKeyException raced) {
            settingMapper.update(null, updates.apply(
                    new UpdateWrapper<AgentProjectSyncSetting>().eq("project_id", projectId)));
        }
    }

    private Object lockFor(int projectId) {
        return projectLocks.computeIfAbsent(projectId, ignored -> new Object());
    }

    private static String normalizeTierStrict(String value) {
        if (value == null || value.isBlank()) {
            throw new IllegalArgumentException("syncTier 不能为空（仅支持 L1 或 L2）");
        }
        String upper = value.trim().toUpperCase(Locale.ROOT);
        if (!TIER_L1.equals(upper) && !TIER_L2.equals(upper)) {
            throw new IllegalArgumentException("不支持的同步档位：" + value + "（仅支持 L1 或 L2）");
        }
        return upper;
    }

    private static String normalizeTierOrDefault(String value) {
        return TIER_L2.equalsIgnoreCase(value) ? TIER_L2 : TIER_L1;
    }

    private static String sanitizeReason(String reason) {
        if (reason == null || reason.isBlank()) {
            return "同步失败";
        }
        return reason.trim();
    }

    private static String truncate(String text) {
        if (text == null || text.length() <= MAX_ERROR_LENGTH) {
            return text;
        }
        return text.substring(0, MAX_ERROR_LENGTH);
    }
}
