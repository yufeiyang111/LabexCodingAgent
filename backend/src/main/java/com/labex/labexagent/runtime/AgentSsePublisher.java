package com.labex.labexagent.runtime;

import com.google.gson.Gson;
import com.labex.entity.AgentRunEvent;
import com.labex.labexagent.dto.AgentEvent;
import com.labex.labexagent.llm.InternalReasoningBoundary;
import com.labex.labexagent.run.ExecutionFence;
import com.labex.labexagent.run.AgentRunLifecycleService;
import java.io.IOException;
import java.util.Comparator;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import org.springframework.web.servlet.mvc.method.annotation.SseEmitter;

public class AgentSsePublisher {
    private static final Gson GSON = new Gson();
    private final SseEmitter emitter;
    private final TransientEventListener transientEventListener;
    private AgentRunLifecycleService lifecycleService;
    private Long taskId;
    private ExecutionFence executionFence;
    private long lastProjectedSequence;
    private boolean connectionClosed;

    public AgentSsePublisher(SseEmitter emitter) {
        this(emitter, null);
    }

    public AgentSsePublisher(SseEmitter emitter, TransientEventListener transientEventListener) {
        this.emitter = emitter;
        this.transientEventListener = transientEventListener;
    }

    /**
     * 内部运行（如子代理任务）没有直连 HTTP 客户端：durable 事件照常落库，
     * transient 事件仍通过 {@link TransientEventListener} 提供给 /subscribe 订阅者，
     * 仅跳过 SSE 帧写出。绝不向客户端返回该 publisher 绑定的 emitter。
     */
    public static AgentSsePublisher detached(TransientEventListener transientEventListener) {
        return new AgentSsePublisher(null, transientEventListener);
    }

    public void bindRun(AgentRunLifecycleService lifecycleService, Long taskId) {
        bindRun(lifecycleService, taskId, null);
    }

    /**
     * Binds the active execution fence so executor-originated durable events cannot outlive their lease.
     */
    public void bindRun(AgentRunLifecycleService lifecycleService, Long taskId, ExecutionFence executionFence) {
        if (lifecycleService == null || taskId == null) {
            throw new IllegalArgumentException("A lifecycle service and task ID are required to bind an agent SSE stream");
        }
        if (executionFence != null && !taskId.equals(executionFence.taskId())) {
            throw new IllegalArgumentException("Execution fence task ID must match the bound agent run");
        }
        this.lifecycleService = lifecycleService;
        this.taskId = taskId;
        this.executionFence = executionFence;
        // Events before binding are replayed by the task subscription; this stream only fills later gaps.
        this.lastProjectedSequence = Math.max(0L, lifecycleService.currentEventSequence(taskId));
    }

        /** 当前 SSE 是否已绑定到可持久化的 Agent run。 */
    public boolean isBound() {
        return this.lifecycleService != null && this.taskId != null;
    }

    public synchronized void send(String type, Object data) throws IOException {
        send(type, data, "");
    }

    /** 使用调用方提供的稳定幂等键追加 durable event；空键保留既有随机事件语义。 */
    public synchronized void send(String type, Object data, String idempotencyKey) throws IOException {
        if (this.lifecycleService == null || this.taskId == null) {
            throw new IllegalStateException(
                    "Durable SSE events require a bound agent run before they can be sent");
        }
        Object safeData = InternalReasoningBoundary.sanitizeEventPayload(type, data);
        String eventKey = idempotencyKey == null || idempotencyKey.isBlank()
                ? "sse-" + this.taskId + "-" + UUID.randomUUID() : idempotencyKey;
        AgentRunEvent event = this.executionFence == null
                ? this.lifecycleService.appendEvent(this.taskId, type, safeData, eventKey)
                : this.lifecycleService.appendEvent(this.executionFence, this.taskId, type, safeData, eventKey);
        if (event == null || event.getSequenceNumber() == null) {
            throw new IllegalStateException("Durable SSE persistence returned no event sequence");
        }
        if (this.connectionClosed) {
            return;
        }
        try {
            projectPersistedThrough(event.getSequenceNumber(), type, safeData);
        } catch (IOException ignored) {
            this.connectionClosed = true;
        }
    }

    public void sendTransient(String type, Object data) throws IOException {
        Object safeData = InternalReasoningBoundary.sanitizeEventPayload(type, data);
        if (this.transientEventListener != null && this.taskId != null) {
            try {
                this.transientEventListener.publish(this.taskId, type, safeData);
            } catch (RuntimeException ignored) {
                // A secondary observer must never disrupt the primary Agent stream.
            }
        }
        if (this.connectionClosed) {
            return;
        }
        try {
            this.sendFrame(null, type, safeData);
        } catch (IOException ignored) {
            // 浏览器只观察 transient 增量；断线不得中断执行，也不得阻止随后 FINAL 等 durable 事实落库。
            this.connectionClosed = true;
        }
    }

    /**
     * 空闲保活注释帧。长命令期间这条连接几分钟没有事件，代理与浏览器会把静默连接回收成半开状态；
     * 注释帧既保活，也让前端能区分"连接存活但无事件"与"连接已死"。
     */
    public synchronized void sendKeepalive() {
        if (this.emitter == null || this.connectionClosed) {
            return;
        }
        try {
            this.emitter.send(SseEmitter.event().comment("keepalive"));
        } catch (IOException | RuntimeException ignored) {
            this.connectionClosed = true;
        }
    }

    @FunctionalInterface
    public interface TransientEventListener {
        void publish(Long taskId, String type, Object data);
    }

    public synchronized void sendPersisted(Long sequenceNumber, String type, Object data) throws IOException {
        Object safeData = InternalReasoningBoundary.sanitizeEventPayload(type, data);
        if (!isBound()) {
            this.sendFrame(sequenceNumber, type, safeData);
            return;
        }
        if (sequenceNumber == null || sequenceNumber <= 0L || sequenceNumber <= lastProjectedSequence) {
            return;
        }
        projectPersistedThrough(sequenceNumber, type, safeData);
    }

    /**
     * 先补齐数据库中已经提交但当前连接尚未观察到的事件，再投影目标 sequence。
     * 这保证工具事务内事件不会被外围后续事件越过并被前端单调游标丢弃。
     */
    private void projectPersistedThrough(long targetSequence, String fallbackType, Object fallbackData)
            throws IOException {
        if (connectionClosed || targetSequence <= lastProjectedSequence) {
            return;
        }
        int batches = 0;
        while (lastProjectedSequence < targetSequence && batches++ < 32) {
            List<AgentRunEvent> events = lifecycleService.eventsAfter(
                    taskId, lastProjectedSequence, targetSequence);
            if (events == null || events.isEmpty()) {
                break;
            }
            long before = lastProjectedSequence;
            List<AgentRunEvent> ordered = events.stream()
                    .filter(event -> event != null && event.getSequenceNumber() != null)
                    .sorted(Comparator.comparing(AgentRunEvent::getSequenceNumber))
                    .toList();
            for (AgentRunEvent event : ordered) {
                long sequence = event.getSequenceNumber();
                if (sequence <= lastProjectedSequence || sequence > targetSequence || connectionClosed) {
                    continue;
                }
                String eventType = event.getEventType() == null || event.getEventType().isBlank()
                        ? fallbackType : event.getEventType();
                Object payload = durablePayload(event, eventType);
                try {
                    sendFrame(sequence, eventType, payload);
                    lastProjectedSequence = sequence;
                } catch (IOException error) {
                    connectionClosed = true;
                    throw error;
                }
            }
            if (lastProjectedSequence == before) {
                break;
            }
        }
        if (lastProjectedSequence < targetSequence) {
            sendFrame(targetSequence, fallbackType, fallbackData);
            lastProjectedSequence = targetSequence;
        }
    }

    private Object durablePayload(AgentRunEvent event, String eventType) {
        if (event.getPayload() == null || event.getPayload().isBlank()) {
            return Map.of();
        }
        try {
            Object decoded = GSON.fromJson(event.getPayload(), Object.class);
            return InternalReasoningBoundary.sanitizeEventPayload(eventType, decoded);
        } catch (RuntimeException ignored) {
            return Map.of("message", "Stored Agent event payload is unavailable");
        }
    }

    private void sendFrame(Long sequenceNumber, String type, Object data) throws IOException {
        if (this.emitter == null) {
            return;
        }
        SseEmitter.SseEventBuilder event = SseEmitter.event()
                .name(type)
                .data(GSON.toJson(new AgentEvent(type, data)));
        if (sequenceNumber != null) {
            event.id(String.valueOf(sequenceNumber));
        }
        this.emitter.send(event);
    }
}
