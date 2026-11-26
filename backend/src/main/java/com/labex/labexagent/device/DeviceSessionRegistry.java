package com.labex.labexagent.device;

import com.labex.entity.AgentDevice;
import java.time.Instant;
import java.util.Collection;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import java.util.concurrent.ConcurrentHashMap;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.scheduling.annotation.Scheduled;
import org.springframework.stereotype.Service;
import org.springframework.web.socket.WebSocketSession;

/**
 * 在线设备连接表 + session ticket 注册表（协议 §2、§4.1）。
 *
 * <p>两者放在同一个类里，因为它们描述的是同一个事实的两半：
 * <b>一台设备当前有没有连接、凭哪张票连着</b>。拆开会出现"票还在但连接已断"
 * 与"连接还在但票已过期"两种无法判定的中间态。
 *
 * <h2>为什么只在内存</h2>
 *
 * <p>连接本身是进程内的 WebSocket 对象，跨实例无法转移；ticket 若落库，
 * 另一台实例会验票通过但找不到连接。当前是单实例部署（AGENTS.md 部署拓扑），
 * 内存是唯一正确的选择。多实例部署需要先有会话路由（粘性会话或消息总线），
 * 那时再谈持久化。
 *
 * <p>重启的后果：所有 daemon 的连接断开、ticket 失效，daemon 用 refresh token
 * 重新握手即可——这条路径本来就必须实现（票过期走同一条路），不构成新的失败模式。
 */
@Service
public class DeviceSessionRegistry {

    private static final Logger log = LoggerFactory.getLogger(DeviceSessionRegistry.class);

    /** 一次已认证的连接。{@code session} 为 null 表示票已签发但连接尚未 attach。 */
    public record DeviceSession(String ticketId, String deviceId, Integer userId,
                                Instant issuedAt, Instant expiresAt,
                                WebSocketSession session) {
        DeviceSession withSession(WebSocketSession value) {
            return new DeviceSession(ticketId, deviceId, userId, issuedAt, expiresAt, value);
        }
    }

    private final AgentDeviceProperties properties;
    private final Map<String, DeviceSession> byTicket = new ConcurrentHashMap<>();
    /** deviceId → ticketId。同一设备只保留最新一条连接（旧连接会被主动关闭）。 */
    private final Map<String, String> ticketByDevice = new ConcurrentHashMap<>();

    public DeviceSessionRegistry(AgentDeviceProperties properties) {
        this.properties = properties;
    }

    /**
     * 签发 session ticket。
     *
     * <p>同一设备已有连接时，旧票**立即作废**：一台设备只应有一条活跃连接。
     * 否则用户重启 daemon 后会留下一个僵尸连接，云端往旧连接发消息全部丢失，
     * 而设备列表还显示"在线"。
     */
    public String issue(AgentDevice device) {
        Instant now = Instant.now();
        String ticketId = UUID.randomUUID().toString();
        DeviceSession session = new DeviceSession(ticketId, device.getDeviceId(), device.getUserId(),
                now, now.plus(properties.getSessionTicketTtl()), null);

        String previous = ticketByDevice.get(device.getDeviceId());
        if (previous != null) {
            byTicket.remove(previous);
            log.info("DEVICE_SESSION_SUPERSEDED deviceId={} previousTicket={}", device.getDeviceId(), previous);
        }
        byTicket.put(ticketId, session);
        ticketByDevice.put(device.getDeviceId(), ticketId);
        log.info("DEVICE_SESSION_ISSUED deviceId={} ticketId={} expiresAt={}",
                device.getDeviceId(), ticketId, session.expiresAt());
        return ticketId;
    }

    /** 校验票据；不存在或过期都返回 null。 */
    public DeviceSession find(String ticketId) {
        if (ticketId == null || ticketId.isBlank()) {
            return null;
        }
        DeviceSession session = byTicket.get(ticketId);
        if (session == null) {
            return null;
        }
        if (Instant.now().isAfter(session.expiresAt())) {
            byTicket.remove(ticketId);
            ticketByDevice.remove(session.deviceId(), ticketId);
            return null;
        }
        return session;
    }

    /** 把一条已认证的 WebSocket 连接挂到票据上。 */
    public void attach(String ticketId, WebSocketSession webSocketSession) {
        DeviceSession session = byTicket.get(ticketId);
        if (session == null) {
            return;
        }
        byTicket.put(ticketId, session.withSession(webSocketSession));
    }

    /** 断开时清理。{@code reason} 只进日志，不做状态判定。 */
    public void release(String ticketId, String reason) {
        DeviceSession session = byTicket.remove(ticketId);
        if (session == null) {
            return;
        }
        if (session.deviceId() != null) {
            ticketByDevice.remove(session.deviceId(), ticketId);
        }
        log.info("DEVICE_SESSION_RELEASED deviceId={} ticketId={} reason={}",
                session.deviceId(), ticketId, reason);
    }

    /** 当前在线的连接（有 WebSocket 且未过期）。 */
    public Collection<DeviceSession> onlineSessions() {
        Instant now = Instant.now();
        return byTicket.values().stream()
                .filter(session -> session.session() != null && session.session().isOpen())
                .filter(session -> !now.isAfter(session.expiresAt()))
                .toList();
    }

    /** 某设备当前的票 id；没有记录时返回 null。用于把"设备"翻译成"哪条连接"。 */
    public String ticketOf(String deviceId) {
        if (deviceId == null || deviceId.isBlank()) {
            return null;
        }
        return ticketByDevice.get(deviceId);
    }

    /** 某设备当前是否有活跃连接。 */
    public boolean isOnline(String deviceId) {
        String ticketId = ticketByDevice.get(deviceId);
        if (ticketId == null) {
            return false;
        }
        DeviceSession session = byTicket.get(ticketId);
        return session != null && session.session() != null && session.session().isOpen()
                && !Instant.now().isAfter(session.expiresAt());
    }

    /** 在线设备 id 列表，供设备管理页展示。 */
    public List<String> onlineDeviceIds() {
        return onlineSessions().stream().map(DeviceSession::deviceId).toList();
    }

    /**
     * 吊销时强制下线：踢掉连接，让 daemon 立刻知道。
     *
     * <p>只删表项不够——不关连接，daemon 会一直以为自己在线，
     * 直到下次心跳失败（最多 90 秒），期间用户点"同步到本地"会石沉大海。
     */
    public void kick(String deviceId, String reason) {
        String ticketId = ticketByDevice.get(deviceId);
        if (ticketId == null) {
            return;
        }
        DeviceSession session = byTicket.remove(ticketId);
        ticketByDevice.remove(deviceId, ticketId);
        if (session != null && session.session() != null) {
            try {
                session.session().close(DeviceRevokedCloseStatus.revoked(reason));
            } catch (Exception e) {
                log.warn("DEVICE_SESSION_KICK_FAILED deviceId={} reason={}", deviceId, e.getMessage());
            }
        }
        log.info("DEVICE_SESSION_KICKED deviceId={} reason={}", deviceId, reason);
    }

    /** 定时清理过期票据，避免 map 随握手次数单调增长。 */
    @Scheduled(fixedDelayString = "${labex-agent.device.session-cleanup-interval-ms:60000}")
    public void purgeExpired() {
        Instant now = Instant.now();
        int before = byTicket.size();
        byTicket.entrySet().removeIf(entry -> {
            if (now.isAfter(entry.getValue().expiresAt())) {
                ticketByDevice.remove(entry.getValue().deviceId(), entry.getKey());
                return true;
            }
            return false;
        });
        int removed = before - byTicket.size();
        if (removed > 0) {
            log.debug("DEVICE_SESSIONS_PURGED count={} remaining={}", removed, byTicket.size());
        }
    }

    /** 在线连接数，供监控与测试。 */
    public int liveSessionCount() {
        return byTicket.size();
    }
}
