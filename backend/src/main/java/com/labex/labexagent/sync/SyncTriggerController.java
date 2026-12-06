package com.labex.labexagent.sync;

import com.labex.common.Result;
import com.labex.entity.AgentDevice;
import java.time.Instant;
import java.util.LinkedHashMap;
import java.util.Map;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.lang.Nullable;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.PutMapping;
import org.springframework.web.bind.annotation.RequestBody;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;
import jakarta.servlet.http.HttpServletRequest;

/**
 * 网页触发入口与状态查询（FR-T-01、FR-T-03、FR-T-07）。
 *
 * <h2>触发只投递通知，不承载内容</h2>
 *
 * <p>{@code POST /sync/{workspaceId}/pull} 只做三件事：校验归属、解析目标设备、
 * 投递 {@code sync.notify}。真正的 {@code sync.batch} 是 daemon 回 {@code sync.pull}
 * 之后才产生的（协议 §4.3）——所以本端点返回成功**不等于**同步完成，
 * 它只表示"通知已送达或已排队"。
 *
 * <h2>连点同步只算一次</h2>
 *
 * <p>同一 {@code (deviceId, workspaceId)} 已有进行中的会话时直接返回
 * {@code inProgress=true}，不重复投递通知（FR-T-07 的 AC 是"连点 5 次
 * {@code sync.pull} 计数 == 1"）。判定放在服务端而不是前端：多标签页同时点
 * 时前端互相看不见。
 */
@RestController
@RequestMapping("/sync")
public class SyncTriggerController {

    private static final Logger log = LoggerFactory.getLogger(SyncTriggerController.class);

    private final SyncWorkspaceService workspaceService;
    private final SyncNotifyService notifyService;
    private final SyncSessionRegistry sessions;
    private final SyncAutoTriggerService autoTriggerService;

    public SyncTriggerController(SyncWorkspaceService workspaceService,
                                 SyncNotifyService notifyService,
                                 SyncSessionRegistry sessions) {
        this(workspaceService, notifyService, sessions, null);
    }

    @Autowired
    public SyncTriggerController(SyncWorkspaceService workspaceService,
                                 SyncNotifyService notifyService,
                                 SyncSessionRegistry sessions,
                                 @Nullable SyncAutoTriggerService autoTriggerService) {
        this.workspaceService = workspaceService;
        this.notifyService = notifyService;
        this.sessions = sessions;
        this.autoTriggerService = autoTriggerService;
    }

    /**
     * 触发一次同步。
     *
     * <p>响应里的 {@code queued} 是 UI 三态判据（FR-D-03）：{@code false} → "正在同步"，
     * {@code true} → "设备离线，已排队"。前端不得自己推断——它不知道设备在不在线。
     */
    @PostMapping("/{workspaceId}/pull")
    public Result<Map<String, Object>> trigger(@PathVariable String workspaceId,
                                               HttpServletRequest request) {
        Integer userId = userIdOf(request);
        if (userId == null) {
            return Result.error(-1007, "未登录");
        }
        int projectId;
        AgentDevice device;
        long latestCursor;
        try {
            projectId = workspaceService.requireOwnedProject(userId, workspaceId);
            device = workspaceService.resolveTargetDevice(userId, projectId);
            latestCursor = workspaceService.latestCursor(userId, projectId);
        } catch (IllegalArgumentException e) {
            return Result.error(-1105, e.getMessage());
        }

        SyncSessionRegistry.BeginResult begun = sessions.begin(
                device.getDeviceId(), projectId, latestCursor);
        SyncSession session = begun.session();
        session.rememberBaseUrl(baseUrlOf(request));
        if (!begun.created()) {
            // 已有进行中的会话：不重复投递，只回报状态。
            Map<String, Object> body = describeSession(session, device);
            body.put("queued", false);
            body.put("inProgress", true);
            log.info("SYNC_TRIGGER_DEDUPED projectId={} deviceId={} phase={}",
                    projectId, device.getDeviceId(), session.phase());
            return Result.success(body);
        }

        long appliedCursor = appliedCursorOf(device.getDeviceId(), projectId, latestCursor);
        long pending = workspaceService.countAfter(userId, projectId, appliedCursor);
        SyncNotifyService.NotifyOutcome outcome = notifyService.notify(
                device.getDeviceId(), projectId, workspaceId, latestCursor, pending);

        Map<String, Object> body = describeSession(session, device);
        body.put("queued", outcome.queued());
        body.put("inProgress", false);
        body.put("queueDepth", outcome.queueDepth());
        body.put("latestCursor", latestCursor);
        body.put("appliedCursor", appliedCursor);
        body.put("pendingChangeSets", pending);
        if (outcome.queued()) {
            body.put("message", "设备离线，已排队；设备上线后自动同步");
        }
        log.info("SYNC_TRIGGERED projectId={} deviceId={} latestCursor={} pending={} queued={}",
                projectId, device.getDeviceId(), latestCursor, pending, outcome.queued());
        return Result.success(body);
    }

    /**
     * 同步状态（FR-T-03 第 8 步）。
     *
     * <p>回答"设备走到哪一步"，而不是"云端有多少变更"。两者都要给，但前者才是
     * 用户关心的进度：云端有 500 个 change-set 而设备已应用 500，状态就是"已完成"。
     */
    @GetMapping("/{workspaceId}/status")
    public Result<Map<String, Object>> status(@PathVariable String workspaceId,
                                              HttpServletRequest request) {
        Integer userId = userIdOf(request);
        if (userId == null) {
            return Result.error(-1007, "未登录");
        }
        int projectId;
        AgentDevice device;
        long latestCursor;
        try {
            projectId = workspaceService.requireOwnedProject(userId, workspaceId);
            device = workspaceService.resolveTargetDevice(userId, projectId);
            latestCursor = workspaceService.latestCursor(userId, projectId);
        } catch (IllegalArgumentException e) {
            return Result.error(-1105, e.getMessage());
        }

        long appliedCursor = appliedCursorOf(device.getDeviceId(), projectId, latestCursor);
        SyncSession session = sessions.find(device.getDeviceId(), projectId);
        Map<String, Object> body = session == null
                ? baseStatus(device, latestCursor, appliedCursor)
                : describeSession(session, device);
        body.put("latestCursor", latestCursor);
        body.put("appliedCursor", appliedCursor);
        body.put("pendingChangeSets", workspaceService.countAfter(userId, projectId, appliedCursor));
        body.put("deviceId", device.getDeviceId());
        body.put("deviceName", device.getDeviceName());
        body.put("online", workspaceService.isOnline(device.getDeviceId()));
        // complete 只看游标，不看会话：设备可能在没有会话时（daemon 自行对账）追平。
        body.put("complete", appliedCursor >= latestCursor);
        appendAutoSyncFields(body, projectId, session);
        return Result.success(body);
    }

    /** 查询项目同步档位（L1/L2）与自动同步降级状态（FR-T-04）。 */
    @GetMapping("/{workspaceId}/settings")
    public Result<Map<String, Object>> settings(@PathVariable String workspaceId,
                                                HttpServletRequest request) {
        Integer userId = userIdOf(request);
        if (userId == null) {
            return Result.error(-1007, "未登录");
        }
        int projectId;
        try {
            projectId = workspaceService.requireOwnedProject(userId, workspaceId);
        } catch (IllegalArgumentException e) {
            return Result.error(-1105, e.getMessage());
        }
        if (autoTriggerService == null) {
            return Result.error(-1105, "自动同步设置服务尚未启用");
        }
        return Result.success(toSettingMap(autoTriggerService.findSetting(projectId)));
    }

    /** 切换项目同步档位（L1/L2），关闭 L2 时即时清掉已排队自动通知。 */
    @PutMapping("/{workspaceId}/settings")
    public Result<Map<String, Object>> updateSettings(@PathVariable String workspaceId,
                                                      @RequestBody(required = false) Map<String, Object> payload,
                                                      HttpServletRequest request) {
        Integer userId = userIdOf(request);
        if (userId == null) {
            return Result.error(-1007, "未登录");
        }
        if (autoTriggerService == null) {
            return Result.error(-1105, "自动同步设置服务尚未启用");
        }
        String requestedTier = extractRequestedTier(payload);
        try {
            int projectId = workspaceService.requireOwnedProject(userId, workspaceId);
            SyncAutoTriggerService.SettingSnapshot updated =
                    autoTriggerService.updateSetting(userId, projectId, requestedTier);
            return Result.success(toSettingMap(updated));
        } catch (IllegalArgumentException e) {
            return Result.error(-1105, e.getMessage());
        }
    }

    /**
     * 设置该 workspace 的同步目标设备（FR-T-09「切换活跃设备需显式操作」）。
     *
     * <p>{@code {"deviceId": "<id>"}} 指定设备；{@code {"deviceId": null}} 或空串清除选择、
     * 回到自动解析。与 {@code /settings}（档位）分开：档位是"什么时候同步"，
     * 目标是"同步到哪台"，混在一个 PUT 里会让"只想改档位"的请求意外清掉设备选择。
     */
    @PutMapping("/{workspaceId}/target-device")
    public Result<Map<String, Object>> updateTargetDevice(@PathVariable String workspaceId,
                                                          @RequestBody(required = false) Map<String, Object> payload,
                                                          HttpServletRequest request) {
        Integer userId = userIdOf(request);
        if (userId == null) {
            return Result.error(-1007, "未登录");
        }
        if (autoTriggerService == null) {
            return Result.error(-1105, "同步设置服务尚未启用");
        }
        Object raw = payload == null ? null : payload.get("deviceId");
        String requested = raw == null ? null : String.valueOf(raw);
        try {
            int projectId = workspaceService.requireOwnedProject(userId, workspaceId);
            SyncAutoTriggerService.SettingSnapshot updated =
                    autoTriggerService.updateTargetDevice(userId, projectId, requested);
            Map<String, Object> body = new LinkedHashMap<>();
            body.put("projectId", projectId);
            body.put("targetDeviceId", updated.targetDeviceId());
            return Result.success(body);
        } catch (IllegalArgumentException e) {
            return Result.error(-1105, e.getMessage());
        }
    }

    /**
     * 设备可用性探测（FR-D-01 的判据）。
     *
     * <p>与 {@code /status} 分开的理由：前端在**点同步之前**就要知道该走哪条路径，
     * 而那时还没有会话、没有游标，调 {@code /status} 会连带解析目标设备、查游标、
     * 数待同步条数——一次探测变成三次查询，而且没有设备时会返回错误码。
     *
     * <p>本端点只回答两个布尔：有没有已确认的设备、其中有没有在线的。
     * 没有设备不是错误（用户可能还没装桌面端），所以永远返回 200 + {@code available=false}。
     */
    @GetMapping("/{workspaceId}/device-availability")
    public Result<Map<String, Object>> deviceAvailability(@PathVariable String workspaceId,
                                                          HttpServletRequest request) {
        Integer userId = userIdOf(request);
        if (userId == null) {
            return Result.error(-1007, "未登录");
        }
        int projectId;
        try {
            projectId = workspaceService.requireOwnedProject(userId, workspaceId);
        } catch (IllegalArgumentException e) {
            return Result.error(-1105, e.getMessage());
        }
        Map<String, Object> body = new LinkedHashMap<>();
        try {
            AgentDevice device = workspaceService.resolveTargetDevice(userId, projectId);
            body.put("available", true);
            body.put("online", workspaceService.isOnline(device.getDeviceId()));
            body.put("deviceId", device.getDeviceId());
            body.put("deviceName", device.getDeviceName());
        } catch (IllegalArgumentException noDevice) {
            // 没装桌面端是正常状态，不是错误：前端据此显示"当前使用浏览器同步"。
            body.put("available", false);
            body.put("online", false);
            body.put("reason", noDevice.getMessage());
        }
        return Result.success(body);
    }

    private long appliedCursorOf(String deviceId, int projectId, long latestCursor) {
        SyncWorkspaceService.CursorState cursor = workspaceService.cursorOf(deviceId, projectId);
        return cursor == null ? 0L : Math.min(cursor.appliedCursor(), latestCursor);
    }

    private Map<String, Object> baseStatus(AgentDevice device, long latestCursor, long appliedCursor) {
        Map<String, Object> body = new LinkedHashMap<>();
        body.put("phase", "idle");
        body.put("startedAt", null);
        body.put("updatedAt", null);
        body.put("fileCount", 0);
        body.put("payloadBytes", 0);
        body.put("batchId", null);
        body.put("chunkCount", 0);
        body.put("conflicts", 0);
        body.put("skipped", 0);
        body.put("error", null);
        // 与 describeSession 同形状：前端不必区分"有会话"与"没会话"两种响应。
        body.put("applied", 0);
        body.put("total", 0);
        body.put("currentPath", null);
        body.put("progressPhase", null);
        body.put("deviceId", device.getDeviceId());
        body.put("deviceName", device.getDeviceName());
        body.put("online", workspaceService.isOnline(device.getDeviceId()));
        return body;
    }

    /** 会话 → 响应体。不含分片内容：分片留在服务端内存里只为缺片重发，不该随每次轮询下发。 */
    private Map<String, Object> describeSession(SyncSession session,
                                                AgentDevice device) {
        Map<String, Object> body = new LinkedHashMap<>();
        body.put("phase", session.phase().name().toLowerCase());
        body.put("startedAt", iso(session.startedAt()));
        body.put("updatedAt", iso(session.updatedAt()));
        body.put("fileCount", session.fileCount());
        body.put("payloadBytes", session.payloadBytes());
        body.put("batchId", session.batchId());
        body.put("chunkCount", session.chunks().size());
        body.put("appliedCursor", session.appliedCursor());
        body.put("conflicts", session.conflicts());
        body.put("skipped", session.skipped());
        body.put("error", session.error());
        body.put("deviceId", device.getDeviceId());
        body.put("deviceName", device.getDeviceName());
        body.put("online", workspaceService.isOnline(device.getDeviceId()));
        // 进度快照（FR-P-02）：applied/total/currentPath 来自 daemon 的 sync.progress。
        // 分母为 0 表示还没拿到包（pulling 阶段），前端应显示不确定态而不是 0%。
        body.put("applied", session.progressApplied());
        body.put("total", session.progressTotal());
        body.put("currentPath", session.currentPath());
        body.put("progressPhase", session.progressPhase());
        return body;
    }

    private static String iso(Instant instant) {
        return instant == null ? null : instant.toString();
    }

    /**
     * 构造对外可访问的根地址。
     *
     * <p>与 {@code SyncDeliveryController} 的同名方法一致：取自请求而不来自配置常量。
     * 代理头优先——daemon 实际能连的地址由反代决定，不是后端自己看到的。
     */
    private String baseUrlOf(HttpServletRequest request) {
        String forwardedProto = request.getHeader("X-Forwarded-Proto");
        String forwardedHost = request.getHeader("X-Forwarded-Host");
        String scheme = forwardedProto == null || forwardedProto.isBlank()
                ? request.getScheme() : forwardedProto;
        String host = forwardedHost == null || forwardedHost.isBlank()
                ? request.getHeader("Host") : forwardedHost;
        if (host == null || host.isBlank()) {
            host = request.getServerName() + ":" + request.getServerPort();
        }
        return scheme + "://" + host;
    }

    private void appendAutoSyncFields(Map<String, Object> body, int projectId, SyncSession session) {
        if (autoTriggerService == null) {
            return;
        }
        SyncAutoTriggerService.SettingSnapshot setting = autoTriggerService.findSetting(projectId);
        body.put("syncTier", setting.syncTier());
        body.put("autoSyncEnabled", setting.autoSyncEnabled());
        body.put("autoSyncDowngraded", setting.downgraded());
        body.put("consecutiveFailures", setting.consecutiveFailures());
        body.put("autoSyncMaxFailures", setting.maxConsecutiveFailures());
        body.put("autoSyncError", setting.lastAutoSyncError());
        if (setting.downgraded() && setting.lastAutoSyncError() != null
                && (session == null || session.phase() == SyncSessionRegistry.Phase.FAILED)) {
            body.put("phase", "failed");
            body.put("error", setting.lastAutoSyncError());
        }
    }

    private static Map<String, Object> toSettingMap(SyncAutoTriggerService.SettingSnapshot s) {
        Map<String, Object> body = new LinkedHashMap<>();
        body.put("projectId", s.projectId());
        body.put("syncTier", s.syncTier());
        body.put("autoSyncEnabled", s.autoSyncEnabled());
        body.put("autoSyncDowngraded", s.downgraded());
        body.put("consecutiveFailures", s.consecutiveFailures());
        body.put("maxConsecutiveFailures", s.maxConsecutiveFailures());
        body.put("lastAutoSyncError", s.lastAutoSyncError());
        body.put("downgradedAt", s.downgradedAt() == null ? null : s.downgradedAt().toString());
        body.put("targetDeviceId", s.targetDeviceId());
        return body;
    }

    private static String extractRequestedTier(Map<String, Object> payload) {
        if (payload == null) {
            return null;
        }
        Object syncTier = payload.get("syncTier");
        if (syncTier != null) {
            return String.valueOf(syncTier);
        }
        Object enabled = payload.get("autoSyncEnabled");
        if (enabled instanceof Boolean flag) {
            return flag ? SyncAutoTriggerService.TIER_L2 : SyncAutoTriggerService.TIER_L1;
        }
        return null;
    }

    private Integer userIdOf(HttpServletRequest request) {
        java.security.Principal principal = request.getUserPrincipal();
        if (principal == null) {
            return null;
        }
        try {
            return Integer.valueOf(principal.getName());
        } catch (NumberFormatException e) {
            return null;
        }
    }
}
