package com.labex.labexagent.run;

import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.stereotype.Component;

@Component
public class SubagentPolicy {
    private final AgentSubagentProperties properties;

    public SubagentPolicy() {
        this(new AgentSubagentProperties());
    }

    @Autowired
    public SubagentPolicy(AgentSubagentProperties properties) {
        this.properties = properties == null ? new AgentSubagentProperties() : properties;
    }

    /**
     * 深度制嵌套校验：parentDepth 为主 Agent=0 的派生深度；达到上限后禁止继续派生。
     * 预算约束保持不变；并行度不再计入创建守卫——超出的派发由
     * {@link SubagentDispatchThrottle} 排队，让先派出的跑完再轮到后面的。
     */
    public void validateSpawn(Integer parentDepth, int activeSiblings, int tokenBudget) {
        int effectiveDepth = parentDepth == null ? 0 : Math.max(0, parentDepth);
        if (effectiveDepth >= properties.getMaxSpawnDepth()) {
            throw new IllegalStateException("subagent nesting limit reached (max depth "
                    + properties.getMaxSpawnDepth() + ")");
        }
        if (tokenBudget <= 0) throw new IllegalArgumentException("subagent token budget must be positive");
    }
}