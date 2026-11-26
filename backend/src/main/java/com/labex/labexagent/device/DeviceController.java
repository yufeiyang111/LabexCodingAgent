package com.labex.labexagent.device;

import com.labex.common.Result;
import com.labex.entity.AgentDevice;
import jakarta.servlet.http.HttpServletRequest;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.web.bind.annotation.DeleteMapping;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RequestBody;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

/**
 * 设备管理 REST（协议 §5）。
 *
 * <p>两条调用方，鉴权方式不同：
 * <ul>
 *   <li><b>Web 端</b>（配对码、列表、确认、吊销）用用户 JWT；</li>
 *   <li><b>daemon</b>（register）用配对码本身自证。</li>
 * </ul>
 *
 * <p>{@code /devices/register} 因此要从 {@code SecurityConfig} 放行——
 * daemon 还没有任何用户凭据，这正是它来换凭据的地方。
 */
@RestController
@RequestMapping("/devices")
public class DeviceController {

    private static final Logger log = LoggerFactory.getLogger(DeviceController.class);

    /** 配对码请求体。 */
    public static class PairCodeRequest {
        // 无字段：归属用户来自 JWT。
    }

    /** daemon 注册请求体（协议 §5）。 */
    public static class RegisterRequest {
        private String pairCode;
        private String pubkeyFingerprint;
        private String os;
        private String osVersion;
        private String hostname;
        private String daemonVersion;

        public String getPairCode() {
            return pairCode;
        }

        public void setPairCode(String value) {
            pairCode = value;
        }

        public String getPubkeyFingerprint() {
            return pubkeyFingerprint;
        }

        public void setPubkeyFingerprint(String value) {
            pubkeyFingerprint = value;
        }

        public String getOs() {
            return os;
        }

        public void setOs(String value) {
            os = value;
        }

        public String getOsVersion() {
            return osVersion;
        }

        public void setOsVersion(String value) {
            osVersion = value;
        }

        public String getHostname() {
            return hostname;
        }

        public void setHostname(String value) {
            hostname = value;
        }

        public String getDaemonVersion() {
            return daemonVersion;
        }

        public void setDaemonVersion(String value) {
            daemonVersion = value;
        }
    }

    /** 确认 / 吊销请求体。 */
    public static class RevokeRequest {
        private String reason;

        public String getReason() {
            return reason;
        }

        public void setReason(String value) {
            reason = value;
        }
    }

    private final DevicePairCodeService pairCodeService;
    private final AgentDeviceService deviceService;
    private final DeviceSessionRegistry sessionRegistry;

    public DeviceController(DevicePairCodeService pairCodeService,
                            AgentDeviceService deviceService,
                            DeviceSessionRegistry sessionRegistry) {
        this.pairCodeService = pairCodeService;
        this.deviceService = deviceService;
        this.sessionRegistry = sessionRegistry;
    }

    /**
     * 生成配对码（Web）。
     *
     * <p>返回明文码与过期时间。码只在这一刻可见——之后库里只有哈希。
     */
    @PostMapping("/pair-code")
    public Result<Map<String, Object>> issuePairCode(HttpServletRequest request) {
        Integer userId = userIdOf(request);
        if (userId == null) {
            return Result.error(-1007, "未登录");
        }
        try {
            String code = pairCodeService.issue(userId);
            Map<String, Object> body = new LinkedHashMap<>();
            // 显示成 ABCD-1234 便于人工抄写；服务端消费时会去掉连字符。
            body.put("code", code.substring(0, 4) + "-" + code.substring(4));
            body.put("expiresInSeconds", pairCodeService.ttlSeconds());
            return Result.success(body);
        } catch (Exception e) {
            log.info("PAIR_CODE_ISSUE_FAILED userId={} reason={}", userId, e.getMessage());
            return Result.error("配对码生成失败：" + e.getMessage());
        }
    }

    /**
     * 设备注册（daemon，无需 JWT）。
     *
     * <p>配对码是唯一凭据。返回的 {@code refreshToken} **只出现这一次**，
     * daemon 必须立刻存进系统凭据库。
     */
    @PostMapping("/register")
    public Result<Map<String, Object>> register(@RequestBody RegisterRequest body) {
        if (body == null || body.getPairCode() == null || body.getPairCode().isBlank()) {
            return Result.error(-1102, "配对码不能为空");
        }
        try {
            DevicePairCodeService.ConsumeOutcome outcome = pairCodeService.consume(body.getPairCode());
            if (outcome.result() != DevicePairCodeService.ConsumeResult.OK) {
                return switch (outcome.result()) {
                    case EXPIRED -> Result.error(-1102, "配对码已过期，请在网页重新生成");
                    case ALREADY_USED -> Result.error(-1102, "配对码已被使用，请在网页重新生成");
                    default -> Result.error(-1102, "配对码无效");
                };
            }
            AgentDeviceService.Registration registration = deviceService.register(
                    outcome.userId(), body.getPairCode(), body.getPubkeyFingerprint(),
                    body.getOs(), body.getOsVersion(), body.getHostname(), body.getDaemonVersion());
            Map<String, Object> payload = new LinkedHashMap<>();
            payload.put("deviceId", registration.device().getDeviceId());
            payload.put("refreshToken", registration.refreshToken());
            // 新设备是 pending：必须由用户在网页点「确认添加」才能连上。
            payload.put("status", registration.device().getStatus());
            payload.put("nextStep", "请在网页「设备管理」中确认添加此设备");
            return Result.success(payload);
        } catch (IllegalArgumentException e) {
            return Result.error(-1101, e.getMessage());
        } catch (Exception e) {
            log.warn("DEVICE_REGISTER_FAILED reason={}", e.getMessage());
            return Result.error("设备注册失败：" + e.getMessage());
        }
    }

    /** 当前用户的设备列表（Web）。含在线状态，来自内存连接表。 */
    @GetMapping
    public Result<List<Map<String, Object>>> list(HttpServletRequest request) {
        Integer userId = userIdOf(request);
        if (userId == null) {
            return Result.error(-1007, "未登录");
        }
        List<Map<String, Object>> devices = deviceService.listByUser(userId).stream()
                .map(device -> describe(device, sessionRegistry.isOnline(device.getDeviceId())))
                .toList();
        return Result.success(devices);
    }

    /** 确认添加（Web）：pending → active。 */
    @PostMapping("/{deviceId}/confirm")
    public Result<Map<String, Object>> confirm(@PathVariable String deviceId,
                                               HttpServletRequest request) {
        Integer userId = userIdOf(request);
        if (userId == null) {
            return Result.error(-1007, "未登录");
        }
        try {
            AgentDevice device = deviceService.confirm(userId, deviceId);
            return Result.success(describe(device, sessionRegistry.isOnline(deviceId)));
        } catch (IllegalArgumentException e) {
            return Result.error(-1101, e.getMessage());
        }
    }

    /**
     * 吊销（Web）：任何状态 → revoked，并在线的立即踢下线。
     *
     * <p>踢线是必须的：只改库不改连接，daemon 会以为自己还在线，
     * 直到下次心跳失败（最多 90 秒），期间用户点「同步到本地」会石沉大海。
     */
    @DeleteMapping("/{deviceId}")
    public Result<Map<String, Object>> revoke(@PathVariable String deviceId,
                                              @RequestBody(required = false) RevokeRequest body,
                                              HttpServletRequest request) {
        Integer userId = userIdOf(request);
        if (userId == null) {
            return Result.error(-1007, "未登录");
        }
        try {
            String reason = body == null || body.getReason() == null || body.getReason().isBlank()
                    ? "用户在设备管理页吊销" : body.getReason();
            AgentDevice device = deviceService.revoke(userId, deviceId, reason);
            sessionRegistry.kick(deviceId, reason);
            return Result.success(describe(device, false));
        } catch (IllegalArgumentException e) {
            return Result.error(-1101, e.getMessage());
        }
    }

    /** 把实体转成展示形状。不暴露 {@code refreshTokenHash}。 */
    private Map<String, Object> describe(AgentDevice device, boolean online) {
        Map<String, Object> view = new LinkedHashMap<>();
        view.put("deviceId", device.getDeviceId());
        view.put("deviceName", device.getDeviceName());
        view.put("os", device.getOs());
        view.put("osVersion", device.getOsVersion());
        view.put("hostname", device.getHostname());
        view.put("status", device.getStatus());
        view.put("online", online);
        view.put("daemonVersion", device.getDaemonVersion());
        view.put("boundAt", device.getBoundAt());
        view.put("confirmedAt", device.getConfirmedAt());
        view.put("lastSeenAt", device.getLastSeenAt());
        view.put("revokedAt", device.getRevokedAt());
        view.put("revokeReason", device.getRevokeReason());
        return view;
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
