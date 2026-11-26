package com.labex.labexagent.runtime;

import static org.mockito.ArgumentMatchers.any;
import static org.mockito.Mockito.mock;
import static org.mockito.Mockito.times;
import static org.mockito.Mockito.verify;

import org.junit.jupiter.api.Test;
import org.springframework.web.servlet.mvc.method.annotation.SseEmitter;

class AgentLoopEngineDirectStreamKeepaliveTest {

    @Test
    void directStreamKeepalivesReachLiveHttpStreamsOnly() throws Exception {
        SseEmitter live = mock(SseEmitter.class);
        AgentSsePublisher livePublisher = new AgentSsePublisher(live);
        AgentSsePublisher detachedPublisher = AgentSsePublisher.detached(null);
        AgentLoopEngine.registerActivePublisher(71L, livePublisher);
        // 子代理/ detached 运行没有 HTTP 连接，不应收到保活帧。
        AgentLoopEngine.registerActivePublisher(72L, detachedPublisher);
        try {
            AgentLoopEngine.sendDirectStreamKeepalves();

            verify(live, times(1)).send(any(SseEmitter.SseEventBuilder.class));
        } finally {
            AgentLoopEngine.unregisterActivePublisher(71L, livePublisher);
            AgentLoopEngine.unregisterActivePublisher(72L, detachedPublisher);
        }
    }
}
