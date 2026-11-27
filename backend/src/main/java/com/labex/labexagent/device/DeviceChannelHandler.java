package com.labex.labexagent.device;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.node.ObjectNode;
import java.io.IOException;
import java.time.Instant;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.Executors;
import java.util.concurrent.ScheduledExecutorService;
import java.util.concurrent.TimeUnit;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.stereotype.Component;
import org.springframework.web.socket.CloseStatus;
import org.springframework.web.socket.TextMessage;
import org.springframework.web.socket.WebSocketSession;
import org.springframework.web.socket.handler.TextWebSocketHandler;

/**
 * 设备通道：daemon 主动发起的出站 WSS 长连接（协议 §2、§4.1）。
 *
 * <h2>为什么握手在连接内做，而不是在 HTTP 升级时做</h2>
 *
 * <p>refresh token 不能放进 URL：它会出现在 Caddy 的访问日志、浏览器历史、
 * 任何中间代理的请求行里。终端通道（{@code /ws/terminal}）把 JWT 放 query 是
 * 因为浏览器只能那样带凭据；daemon 是 Go 程序，可以在 {@code auth.hello} 里带。
 *
 * <p>所以这里的生命周期是：
 *
 * <pre>
 * 升级连接（不鉴权）→ 等 auth.hello（10s 超时）→ 校验 → 发 hello_ack → 稳态
 * </pre>
 *
 * <p><b>未认证连接的处理</b>：连接建立后立刻只允许一条消息，且必须是 {@code auth.hello}。
 * 任何其它类型都直接关闭，避免出现"未认证连接也能发业务消息"的路径。
 *
 * <h2>业务消息的去向</h2>
 *
 * <p>本类不解析 {@code sync.*}：认证后把消息交给 {@link DeviceMessageListener} 列表里
 * 声明支持该类型的那个。通道只负责"这条连接属于谁"，业务只负责"这条消息什么意思"。
 */
@Component
public class DeviceChannelHandler extends TextWebSocketHandler {

    private static final Logger log = LoggerFactory.getLogger(DeviceChannelHandler.class);

    /** 握手超时：连上之后必须在这个时间内发 auth.hello。 */
    private static final long HANDSHAKE_TIMEOUT_MILLIS = 10_000L;

    /**
     * 执行握手超时的调度器。
     *
     * <p>单线程且 daemon 线程：挂起的连接只有一条，检查动作是"读一个 volatile 字段
     * 然后可能关连接"，不需要并发；用 daemon 线程是为了它不阻止 JVM 退出。
     */
    private static final ScheduledExecutorService handshakeTimeoutExecutor =
            Executors.newSingleThreadScheduledExecutor(runnable -> {
                Thread thread = new Thread(runnable, "device-handshake-timeout");
                thread.setDaemon(true);
                return thread;
            });

    /** 单帧读取上限：协议 §3 规定单消息 ≤ 256KB。分片是分开的多帧，不占这个额度。 */
    private static final int MAX_FRAME_BYTES = 256 * 1024;

    /** 每个连接的状态。挂着它，才能回答"这条连接属于谁、认证了没有"。 */
    private static final class ConnectionState {
        final Instant connectedAt = Instant.now();
        volatile String ticketId;
        volatile String deviceId;
        volatile Integer userId;
        volatile boolean authenticated;
    }

    private final ObjectMapper objectMapper;
    private final AgentDeviceService deviceService;
    private final DeviceSessionRegistry sessionRegistry;
    private final DeviceMessageSender sender;
    private final AgentDeviceProperties properties;
    private final List<DeviceMessageListener> listeners;
    private final DevicePendingNotifier pendingNotifier;
    private final Map<String, ConnectionState> connections = new ConcurrentHashMap<>();

    public DeviceChannelHandler(ObjectMapper objectMapper,
                                AgentDeviceService deviceService,
                                DeviceSessionRegistry sessionRegistry,
                                DeviceMessageSender sender,
                                AgentDeviceProperties properties,
                                List<DeviceMessageListener> listeners,
                                DevicePendingNotifier pendingNotifier) {
        this.objectMapper = objectMapper;
        this.deviceService = deviceService;
        this.sessionRegistry = sessionRegistry;
        this.sender = sender;
        this.properties = properties;
        this.listeners = listeners;
        this.pendingNotifier = pendingNotifier;
    }

    @Override
    public void afterConnectionEstablished(WebSocketSession session) {
        connections.put(session.getId(), new ConnectionState());
        session.setTextMessageSizeLimit(MAX_FRAME_BYTES);
        // 未认证连接必须在上限内发出 auth.hello，否则关闭。
        //
        // 没有这条，一个只在 TCP 层连上、从不发 hello 的连接会一直挂在
        // connections 里占着会话与内存；而它看起来"在线"（WS 层是通的），
        // 排障时会被当成一台正常设备。
        WebSocketSession guarded = session;
        handshakeTimeoutExecutor.schedule(() -> closeIfUnauthenticated(guarded),
                HANDSHAKE_TIMEOUT_MILLIS, TimeUnit.MILLISECONDS);
        log.debug("DEVICE_CHANNEL_OPEN sessionId={}", session.getId());
    }

    private void closeIfUnauthenticated(WebSocketSession session) {
        ConnectionState state = connections.get(session.getId());
        if (state == null || state.authenticated) {
            return;
        }
        log.info("DEVICE_CHANNEL_HANDSHAKE_TIMEOUT sessionId={} timeoutMs={}",
                session.getId(), HANDSHAKE_TIMEOUT_MILLIS);
        closeWith(session, 4408, "auth.hello timeout");
    }

    @Override
    protected void handleTextMessage(WebSocketSession session, TextMessage message) throws Exception {
        ConnectionState state = connections.get(session.getId());
        if (state == null) {
            session.close(CloseStatus.SERVER_ERROR);
            return;
        }
        JsonNode envelope;
        try {
            envelope = objectMapper.readTree(message.getPayload());
        } catch (IOException e) {
            closeWith(session, 4400, "malformed envelope");
            return;
        }
        String type = textOf(envelope, "type");
        String messageId = textOf(envelope, "id");
        if (type == null || type.isBlank()) {
            closeWith(session, 4400, "missing type");
            return;
        }

        if (!state.authenticated) {
            if (!"auth.hello".equals(type)) {
                // 未认证连接只接受 auth.hello。其它类型一律关闭，
                // 避免留下"未认证也能发业务消息"的路径。
                closeWith(session, 4401, "auth.hello required");
                return;
            }
            handleHello(session, state, messageId, envelope.path("payload"));
            return;
        }

        switch (type) {
            case "ping" -> handlePing(session, state, messageId);
            case "pong" -> handlePong(state);
            default -> dispatchBusinessMessage(session, state, messageId, type, envelope.path("payload"));
        }
    }

    /**
     * 转交业务消息。
     *
     * <p>没有监听器时回 {@code UNSUPPORTED_TYPE} 而不是静默丢弃：静默会让 daemon
     * 以为消息被接受，而它等待的响应永远不会来。
     *
     * <p>监听器抛异常归类为 {@code MESSAGE_FAILED} 并**不断开连接**：游标非法、
     * 批次不存在这类错误是单次请求的问题，断开会让设备反复重连、每次重连又重发同一条消息。
     */
    private void dispatchBusinessMessage(WebSocketSession session, ConnectionState state,
                                         String messageId, String type, JsonNode payload) throws IOException {
        for (DeviceMessageListener listener : listeners) {
            if (!listener.supports(type)) {
                continue;
            }
            try {
                listener.onMessage(state.deviceId, type, payload);
            } catch (Exception e) {
                log.warn("DEVICE_MESSAGE_FAILED deviceId={} type={} reason={}",
                        state.deviceId, type, e.getMessage());
                sendError(session, messageId, "MESSAGE_FAILED",
                        e.getMessage() == null ? "消息处理失败" : e.getMessage());
            }
            return;
        }
        handleUnsupported(session, messageId, type);
    }

    /**
     * 处理 auth.hello（协议 §4.1）。
     *
     * <p>失败原因分成三种错误码，因为 daemon 的动作完全不同：
     * {@code DEVICE_PENDING_CONFIRM} 可以重试（用户去网页点确认），
     * {@code DEVICE_REVOKED} 必须清凭据，{@code PROTOCOL_OUT_OF_RANGE} 必须升级。
     */
    private void handleHello(WebSocketSession session, ConnectionState state,
                             String messageId, JsonNode payload) throws IOException {
        String deviceId = textOf(payload, "device_id");
        String refreshToken = textOf(payload, "refresh_token");
        int protocolVersion = payload.path("protocol_version").asInt(0);
        String daemonVersion = textOf(payload, "daemon_version");
        String os = textOf(payload, "os");
        String hostname = textOf(payload, "hostname");

        if (deviceId == null || refreshToken == null) {
            sendError(session, messageId, "TOKEN_INVALID", "device_id 与 refresh_token 必填");
            closeWith(session, 4401, "missing credentials");
            return;
        }
        if (!properties.supportsProtocol(protocolVersion)) {
            sendError(session, messageId, "PROTOCOL_OUT_OF_RANGE",
                    "协议版本 " + protocolVersion + " 不在 [" + properties.getProtocolMin()
                            + "," + properties.getProtocolMax() + "] 区间内，请升级 daemon");
            closeWith(session, 4426, "protocol out of range");
            return;
        }

        AgentDeviceService.CredentialVerdict verdict =
                deviceService.verifyRefreshToken(deviceId, refreshToken);
        switch (verdict) {
            case OK -> {
                // 继续
            }
            case PENDING_CONFIRM -> {
                sendError(session, messageId, "DEVICE_PENDING_CONFIRM",
                        "设备已注册但尚未在网页确认添加。请打开设备管理页点击「确认添加」");
                closeWith(session, 4403, "pending confirm");
                return;
            }
            case REVOKED -> {
                sendError(session, messageId, "DEVICE_REVOKED", "设备已被吊销，请重新配对");
                closeWith(session, 4401, "device revoked");
                return;
            }
            case BAD_CREDENTIAL, UNKNOWN_DEVICE -> {
                sendError(session, messageId, "TOKEN_INVALID", "设备凭据无效");
                closeWith(session, 4401, "invalid credentials");
                return;
            }
        }

        // 握手成功。自报的 os/hostname/version 只更新展示字段，不参与任何判定：
        // 它们是 daemon 说的，不是我们验过的。
        deviceService.touch(deviceId, daemonVersion);
        String ticketId = sessionRegistry.issue(deviceService.findByDeviceId(deviceId));
        sessionRegistry.attach(ticketId, session);
        state.ticketId = ticketId;
        state.deviceId = deviceId;
        state.authenticated = true;

        ObjectNode ack = objectMapper.createObjectNode();
        ack.put("id", newId());
        ack.put("type", "auth.hello_ack");
        ack.put("ts", System.currentTimeMillis());
        ObjectNode body = ack.putObject("payload");
        body.put("session_ticket", ticketId);
        body.put("session_ttl_ms", properties.getSessionTicketTtl().toMillis());
        body.put("server_time", System.currentTimeMillis());
        ObjectNode range = body.putObject("protocol_range");
        range.put("min", properties.getProtocolMin());
        range.put("max", properties.getProtocolMax());
        body.put("heartbeat_interval_ms", properties.getHeartbeatInterval().toMillis());
        body.put("device_name", deviceService.findByDeviceId(deviceId).getDeviceName());
        // FR-T-05：离线期间积压的待办数与有效项目列表。daemon 用它决定"连上就对哪些项目兜底对账"还是"静默等触发"。
        body.put("pending_counts", pendingNotifier.pendingCount(deviceId));
        var workspaceIdsArray = body.putArray("pending_workspace_ids");
        for (String wsId : pendingNotifier.pendingWorkspaceIds(deviceId)) {
            workspaceIdsArray.add(wsId);
        }
        // 自报字段与实测值的偏差进日志，用于排障"这台机器时钟明显错了"。
        logHandshakeSkew(payload, os, hostname);
        send(session, ack);

        log.info("DEVICE_CHANNEL_AUTHENTICATED deviceId={} protocol={} daemonVersion={} sessionId={}",
                deviceId, protocolVersion, daemonVersion, session.getId());

        // hello_ack 已发出、连接可写，此刻补发离线期间的待办通知。
        // 放在 ack 之后而不是之前：daemon 只有先拿到 session ticket 才会处理业务消息。
        int flushed = pendingNotifier.flush(deviceId);
        if (flushed > 0) {
            log.info("DEVICE_PENDING_FLUSHED deviceId={} count={}", deviceId, flushed);
        }
    }

    /** ping → pong，并刷新 last_seen_at（协议 §2 心跳）。 */
    private void handlePing(WebSocketSession session, ConnectionState state, String messageId)
            throws IOException {
        deviceService.touch(state.deviceId, null);
        ObjectNode pong = objectMapper.createObjectNode();
        pong.put("id", messageId == null || messageId.isBlank() ? newId() : messageId);
        pong.put("type", "pong");
        pong.put("ts", System.currentTimeMillis());
        ObjectNode body = pong.putObject("payload");
        body.put("server_time", System.currentTimeMillis());
        send(session, pong);
    }

    /** daemon 主动回的 pong（用于云端发起心跳时）。同样只刷新在线时间。 */
    private void handlePong(ConnectionState state) {
        deviceService.touch(state.deviceId, null);
    }

    /**
     * 未实现的消息类型。
     *
     * <p>回 {@code error} 而不是静默丢弃：静默会让 daemon 以为消息被接受，
     * 而离线排队的条目永远不会被消费。命令执行（{@code cmd.*}）属于 I6。
     */
    private void handleUnsupported(WebSocketSession session, String messageId, String type)
            throws IOException {
        sendError(session, messageId, "UNSUPPORTED_TYPE", "本版本尚未实现消息类型 " + type);
    }

    @Override
    public void afterConnectionClosed(WebSocketSession session, CloseStatus status) {
        ConnectionState state = connections.remove(session.getId());
        if (state != null && state.ticketId != null) {
            sessionRegistry.release(state.ticketId, String.valueOf(status.getCode()));
        }
        log.debug("DEVICE_CHANNEL_CLOSED sessionId={} code={} reason={}",
                session.getId(), status.getCode(), status.getReason());
    }

    @Override
    public void handleTransportError(WebSocketSession session, Throwable exception) {
        log.warn("DEVICE_CHANNEL_TRANSPORT_ERROR sessionId={} reason={}",
                session.getId(), exception.getMessage());
        connections.remove(session.getId());
    }

    /** 已认证连接数，供监控与测试。 */
    public int authenticatedConnectionCount() {
        return (int) connections.values().stream().filter(state -> state.authenticated).count();
    }

    /** 向某台设备推一条消息。转发到 {@link DeviceMessageSender}，保持调用方习惯。 */
    public boolean send(String deviceId, String type, String idempotencyKey, Object payloadObject) {
        return sender.sendToDevice(deviceId, type, idempotencyKey, payloadObject);
    }

    private void send(WebSocketSession session, ObjectNode envelope) throws IOException {
        synchronized (session) {
            session.sendMessage(new TextMessage(objectMapper.writeValueAsString(envelope)));
        }
    }

    private void sendError(WebSocketSession session, String messageId, String code, String message)
            throws IOException {
        ObjectNode error = objectMapper.createObjectNode();
        error.put("id", messageId == null || messageId.isBlank() ? newId() : messageId + ":error");
        error.put("type", "auth.error");
        error.put("ts", System.currentTimeMillis());
        ObjectNode body = error.putObject("payload");
        body.put("code", code);
        body.put("message", message);
        send(session, error);
    }

    private void closeWith(WebSocketSession session, int code, String reason) {
        try {
            session.close(new CloseStatus(code, reason));
        } catch (IOException e) {
            log.debug("DEVICE_CHANNEL_CLOSE_FAILED sessionId={} reason={}", session.getId(), e.getMessage());
        }
    }

    private void logHandshakeSkew(JsonNode payload, String os, String hostname) {
        long clientTime = payload.path("client_time").asLong(0L);
        if (clientTime <= 0L) {
            return;
        }
        long skewMillis = Math.abs(System.currentTimeMillis() - clientTime);
        if (skewMillis > properties.getClockSkewTolerance().toMillis()) {
            log.warn("DEVICE_CLOCK_SKEW deviceOs={} hostname={} skewMinutes={}",
                    os, hostname, skewMillis / 60_000);
        }
    }

    private static String textOf(JsonNode node, String field) {
        JsonNode value = node.get(field);
        if (value == null || value.isNull()) {
            return null;
        }
        String text = value.asText();
        return text == null || text.isBlank() ? null : text;
    }

    private static String newId() {
        return "msg_" + java.util.UUID.randomUUID().toString().replace("-", "");
    }
}
