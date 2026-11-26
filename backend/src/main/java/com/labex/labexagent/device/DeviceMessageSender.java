package com.labex.labexagent.device;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.node.ObjectNode;
import java.io.IOException;
import java.util.UUID;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.stereotype.Component;
import org.springframework.web.socket.TextMessage;
import org.springframework.web.socket.WebSocketSession;

/**
 * 向某台在线设备推送一条服务端消息（S→C）。
 *
 * <p>从 {@link DeviceChannelHandler} 拆出来的原因：投递方（同步通知、进度、规则集）
 * 不该依赖 WebSocket 处理器本身。处理器负责"连接怎么建立与鉴权"，
 * 投递只关心"这台设备现在有没有一条可写的连接"。
 *
 * <p>返回 {@code false} 而不是抛异常：设备离线是正常状态（用户合盖、断网），
 * 调用方据此走排队分支，而不是把一次正常触发变成 500。
 */
@Component
public class DeviceMessageSender {

    private static final Logger log = LoggerFactory.getLogger(DeviceMessageSender.class);

    private final ObjectMapper objectMapper;
    private final DeviceSessionRegistry sessionRegistry;

    public DeviceMessageSender(ObjectMapper objectMapper, DeviceSessionRegistry sessionRegistry) {
        this.objectMapper = objectMapper;
        this.sessionRegistry = sessionRegistry;
    }

    /** 设备当前是否有可写连接。 */
    public boolean isOnline(String deviceId) {
        return sessionRegistry.isOnline(deviceId);
    }

    /**
     * 发一条消息。设备不在线、连接已关闭或写失败都返回 false。
     *
     * <p>同步写：调用方需要"发出去了没有"这个事实来决定返回 queued 还是 delivered。
     * WebSocket 写是内存操作，真正的网络阻塞由容器负责，这里不会长时间停留。
     */
    public boolean sendToDevice(String deviceId, String type, String idempotencyKey, Object payload) {
        String ticketId = sessionRegistry.ticketOf(deviceId);
        if (ticketId == null) {
            return false;
        }
        DeviceSessionRegistry.DeviceSession session = sessionRegistry.find(ticketId);
        if (session == null || session.session() == null || !session.session().isOpen()) {
            return false;
        }
        ObjectNode envelope = objectMapper.createObjectNode();
        envelope.put("id", "msg_" + UUID.randomUUID().toString().replace("-", ""));
        envelope.put("type", type);
        envelope.put("ts", System.currentTimeMillis());
        if (idempotencyKey != null && !idempotencyKey.isBlank()) {
            envelope.put("idempotency_key", idempotencyKey);
        }
        envelope.set("payload", objectMapper.valueToTree(payload));
        return sendRaw(session.session(), envelope);
    }

    private boolean sendRaw(WebSocketSession session, ObjectNode envelope) {
        try {
            // WebSocketSession 不是线程安全的：并发发送会交错写出半帧。
            synchronized (session) {
                session.sendMessage(new TextMessage(objectMapper.writeValueAsString(envelope)));
            }
            return true;
        } catch (IOException | IllegalStateException e) {
            log.warn("DEVICE_SEND_FAILED sessionId={} reason={}", session.getId(), e.getMessage());
            return false;
        }
    }
}
