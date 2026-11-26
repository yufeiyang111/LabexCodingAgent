package com.labex.labexagent.run;

import static org.junit.jupiter.api.Assertions.assertDoesNotThrow;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import org.junit.jupiter.api.Test;
import org.springframework.stereotype.Component;

class SubagentPolicyTest {
    private final SubagentPolicy policy = new SubagentPolicy();

    @Test
    void allowsBoundedTopLevelSpawn() {
        // null 视为主 Agent（深度 0），可派发第 1 层子代理。
        assertDoesNotThrow(() -> policy.validateSpawn(null, 3, 100));
    }

    @Test
    void rejectsBeyondDepthLimit() {
        int maxDepth = new AgentSubagentProperties().getMaxSpawnDepth();
        assertDoesNotThrow(() -> policy.validateSpawn(maxDepth - 1, 0, 100));
        assertThrows(IllegalStateException.class, () -> policy.validateSpawn(maxDepth, 0, 100));
    }

    @Test
    void parallelismIsQueuedByTheThrottleNotRejectedByThePolicy() {
        int maxParallel = new AgentSubagentProperties().getMaxParallel();
        // 超出行数不再由创建守卫拒绝；SubagentDispatchThrottle 负责排队放行。
        assertDoesNotThrow(() -> policy.validateSpawn(null, maxParallel, 100));
        assertThrows(IllegalArgumentException.class, () -> policy.validateSpawn(null, 0, 0));
    }

    @Test
    void isRegisteredForInjectionIntoSubagentServices() {
        assertTrue(SubagentPolicy.class.isAnnotationPresent(Component.class));
    }
}
