package com.labex.labexagent.device;

import com.baomidou.mybatisplus.core.conditions.query.LambdaQueryWrapper;
import com.baomidou.mybatisplus.core.conditions.update.LambdaUpdateWrapper;
import com.labex.entity.AgentDevice;
import com.labex.mapper.AgentDeviceMapper;
import java.time.LocalDateTime;
import java.util.List;
import java.util.UUID;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.stereotype.Service;
import org.springframework.transaction.annotation.Transactional;

/**
 * 设备的注册、确认、吊销与凭据校验（规划 §4.7、协议 §5）。
 *
 * <h2>状态机</h2>
 *
 * <pre>
 * register → pending ──confirm──→ active ──revoke──→ revoked
 * </pre>
 *
 * <p>只有 {@code active} 能换取 session ticket。{@code pending} 存在的意义是：
 * 配对码被用掉的那一刻设备还不能用，必须由用户在 Web 端再确认一次。
 * 这样即使配对码泄露，攻击者也只能把设备挂成 {@code pending}，用户会在设备列表里看见。
 */
@Service
public class AgentDeviceService {

    private static final Logger log = LoggerFactory.getLogger(AgentDeviceService.class);

    /** 设备状态取值。 */
    public static final String STATUS_PENDING = "pending";
    public static final String STATUS_ACTIVE = "active";
    public static final String STATUS_REVOKED = "revoked";

    /** 注册结果：{@code refreshToken} 明文只在这里出现一次。 */
    public record Registration(AgentDevice device, String refreshToken) {
    }

    /** 凭据校验结果。 */
    public enum CredentialVerdict {
        /** 通过。 */
        OK,
        /** 设备不存在。 */
        UNKNOWN_DEVICE,
        /** 凭据不匹配。 */
        BAD_CREDENTIAL,
        /** 设备尚未被 Web 确认。 */
        PENDING_CONFIRM,
        /** 设备已被吊销。 */
        REVOKED;
    }

    private final AgentDeviceMapper mapper;

    public AgentDeviceService(AgentDeviceMapper mapper) {
        this.mapper = mapper;
    }

    /**
     * 用已消费的配对码注册一台设备。
     *
     * <p>{@code pubkeyFingerprint} 与 {@code refreshToken} 都由调用方传入/返回，
     * 服务端只保存摘要。设备名默认取主机名，用户可以之后改。
     */
    @Transactional
    public Registration register(Integer userId, String pairCode, String pubkeyFingerprint,
                                 String os, String osVersion, String hostname, String daemonVersion) {
        if (pubkeyFingerprint == null || pubkeyFingerprint.isBlank()) {
            throw new IllegalArgumentException("公钥指纹不能为空");
        }
        String deviceId = UUID.randomUUID().toString();
        String refreshToken = DeviceCredentials.newRefreshToken();
        LocalDateTime now = LocalDateTime.now();

        AgentDevice device = new AgentDevice();
        device.setDeviceId(deviceId);
        device.setUserId(userId);
        device.setDeviceName(hostname == null || hostname.isBlank() ? "未命名设备" : hostname);
        device.setOs(normalizeOs(os));
        device.setOsVersion(truncate(osVersion, 64));
        device.setHostname(truncate(hostname, 128));
        device.setPubkeyFingerprint(truncate(pubkeyFingerprint, 128));
        device.setRefreshTokenHash(DeviceCredentials.digest(refreshToken));
        device.setStatus(STATUS_PENDING);
        device.setDaemonVersion(truncate(daemonVersion, 32));
        device.setBoundAt(now);
        mapper.insert(device);

        log.info("DEVICE_REGISTERED deviceId={} userId={} os={} hostname={} status=pending",
                deviceId, userId, device.getOs(), device.getHostname());
        return new Registration(device, refreshToken);
    }

    /**
     * Web 端确认添加：pending → active。
     *
     * <p>幂等：已经 active 的设备再次确认不报错、不改状态，只回当前状态。
     */
    @Transactional
    public AgentDevice confirm(Integer userId, String deviceId) {
        AgentDevice device = requireOwned(userId, deviceId);
        if (STATUS_REVOKED.equals(device.getStatus())) {
            throw new IllegalArgumentException("设备已吊销，不能重新确认");
        }
        if (STATUS_ACTIVE.equals(device.getStatus())) {
            return device;
        }
        LocalDateTime now = LocalDateTime.now();
        mapper.update(null, new LambdaUpdateWrapper<AgentDevice>()
                .eq(AgentDevice::getDeviceId, deviceId)
                .eq(AgentDevice::getStatus, STATUS_PENDING)
                .set(AgentDevice::getStatus, STATUS_ACTIVE)
                .set(AgentDevice::getConfirmedAt, now));
        log.info("DEVICE_CONFIRMED deviceId={} userId={}", deviceId, userId);
        return requireOwned(userId, deviceId);
    }

    /**
     * 吊销设备：任何状态 → revoked。
     *
     * <p>吊销不删行：{@code last_seen_at}、{@code bound_at} 是审计依据，
     * 而"这台设备曾经存在过"本身就是要回答的问题。
     */
    @Transactional
    public AgentDevice revoke(Integer userId, String deviceId, String reason) {
        AgentDevice device = requireOwned(userId, deviceId);
        if (STATUS_REVOKED.equals(device.getStatus())) {
            return device;
        }
        LocalDateTime now = LocalDateTime.now();
        mapper.update(null, new LambdaUpdateWrapper<AgentDevice>()
                .eq(AgentDevice::getDeviceId, deviceId)
                .set(AgentDevice::getStatus, STATUS_REVOKED)
                .set(AgentDevice::getRevokedAt, now)
                .set(AgentDevice::getRevokeReason, truncate(reason, 255)));
        log.info("DEVICE_REVOKED deviceId={} userId={} reason={}", deviceId, userId, reason);
        return requireOwned(userId, deviceId);
    }

    /**
     * 校验 refresh token 能否换取 session ticket。
     *
     * <p>三种失败原因分开返回，因为 daemon 的反应不同：
     * <ul>
     *   <li>{@code PENDING_CONFIRM} → 提示用户去网页点确认，可重试；</li>
     *   <li>{@code REVOKED} → 清除本地凭据，要求重新配对；</li>
     *   <li>{@code BAD_CREDENTIAL} / {@code UNKNOWN_DEVICE} → 同上，但更可能是设备被换掉了。</li>
     * </ul>
     */
    public CredentialVerdict verifyRefreshToken(String deviceId, String refreshToken) {
        if (deviceId == null || deviceId.isBlank() || refreshToken == null || refreshToken.isBlank()) {
            return CredentialVerdict.UNKNOWN_DEVICE;
        }
        AgentDevice device = findByDeviceId(deviceId);
        if (device == null) {
            return CredentialVerdict.UNKNOWN_DEVICE;
        }
        if (!DeviceCredentials.matches(device.getRefreshTokenHash(),
                DeviceCredentials.digest(refreshToken))) {
            return CredentialVerdict.BAD_CREDENTIAL;
        }
        if (STATUS_REVOKED.equals(device.getStatus())) {
            return CredentialVerdict.REVOKED;
        }
        if (STATUS_PENDING.equals(device.getStatus())) {
            return CredentialVerdict.PENDING_CONFIRM;
        }
        return CredentialVerdict.OK;
    }

    /** 心跳更新。只在设备存在时写，不影响任何判定。 */
    public void touch(String deviceId, String daemonVersion) {
        if (deviceId == null || deviceId.isBlank()) {
            return;
        }
        mapper.update(null, new LambdaUpdateWrapper<AgentDevice>()
                .eq(AgentDevice::getDeviceId, deviceId)
                .set(AgentDevice::getLastSeenAt, LocalDateTime.now())
                .set(daemonVersion != null && !daemonVersion.isBlank(),
                        AgentDevice::getDaemonVersion, truncate(daemonVersion, 32)));
    }

    public AgentDevice findByDeviceId(String deviceId) {
        if (deviceId == null || deviceId.isBlank()) {
            return null;
        }
        return mapper.selectOne(new LambdaQueryWrapper<AgentDevice>()
                .eq(AgentDevice::getDeviceId, deviceId));
    }

    /** 当前用户的设备列表，按绑定时间倒序（同秒按自增 id 倒序兜底，保证最近绑定一定在前）。 */
    public List<AgentDevice> listByUser(Integer userId) {
        return mapper.selectList(new LambdaQueryWrapper<AgentDevice>()
                .eq(AgentDevice::getUserId, userId)
                .orderByDesc(AgentDevice::getBoundAt)
                .orderByDesc(AgentDevice::getId));
    }

    private AgentDevice requireOwned(Integer userId, String deviceId) {
        AgentDevice device = findByDeviceId(deviceId);
        if (device == null || !device.getUserId().equals(userId)) {
            // 不区分"不存在"与"不是你的"：区分它们等于给出设备枚举能力。
            throw new IllegalArgumentException("设备不存在");
        }
        return device;
    }

    private static String normalizeOs(String os) {
        if (os == null || os.isBlank()) {
            return "unknown";
        }
        String normalized = os.trim().toLowerCase();
        return truncate(normalized, 16);
    }

    private static String truncate(String value, int max) {
        if (value == null) {
            return null;
        }
        String trimmed = value.trim();
        return trimmed.length() <= max ? trimmed : trimmed.substring(0, max);
    }
}
