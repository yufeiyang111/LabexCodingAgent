package com.labex.labexagent.run;

import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.Semaphore;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.context.ApplicationListener;
import org.springframework.stereotype.Service;

/**
 * 子代理派发的并发闸门：同一父任务下的第 5 个及以后子代理进入 FIFO 排队，等先派出的子任务到达真终态后放行。
 *
 * <p>历史行为是创建时直接抛 "subagent parallelism limit reached"，一次派发 5 个子代理的批任务会丢失全部
 * 超额子代理的报告。排队不改写任务状态机：等待中的子代理行保持 queued，直到拿到许可后才创建子任务，
 * 因此 {@link AgentSubagentService#create} 的 active 计数（queued/running/waiting_user）天然不超过上限。</p>
 *
 * <p>许可的获取与释放都从主工具批执行器的线程上发生：获取发生在 dispatch 前，释放在引擎 runLoop 的
 * finally 中经 {@link SubagentCompletionRegistry} 触发。顺序一致性由两个事实保证：同一批的 dispatch
 * 在主线程上串行，引擎 finally 按到达顺序调用。</p>
 */
@Service
public class SubagentDispatchThrottle implements ApplicationListener<SubagentCompletionRegistry.SubagentFinishedEvent> {
    private static final Logger log = LoggerFactory.getLogger(SubagentDispatchThrottle.class);

    private final AgentSubagentProperties properties;
    private final Map<Long, Semaphore> slots = new ConcurrentHashMap<>();

    @Autowired
    public SubagentDispatchThrottle(AgentSubagentProperties properties) {
        this.properties = properties == null ? new AgentSubagentProperties() : properties;
    }

    /** 排队等到一个空闲槽位。主线程派发顺序即等待顺序，先派出的子代理先放行。 */
    public void acquire(Long parentTaskId, String identity) {
        if (parentTaskId == null || parentTaskId <= 0) {
            return;
        }
        Semaphore semaphore = slots.computeIfAbsent(parentTaskId,
                key -> new Semaphore(this.properties.getMaxParallel(), true));
        try {
            semaphore.acquire();
        } catch (InterruptedException interrupted) {
            Thread.currentThread().interrupt();
            throw new IllegalStateException("Subagent dispatch wait was interrupted before a slot opened", interrupted);
        }
        log.info("SUBAGENT_DISPATCH_SLOT_ACQUIRED parentTaskId={} identity={} available={}",
                parentTaskId, identity, semaphore.availablePermits());
    }

    /** 引擎结束子任务时释放一个槽位，唤醒排队中的下一个派发。 */
    public void release(Long parentTaskId) {
        Semaphore semaphore = slots.get(parentTaskId);
        if (semaphore != null) {
            semaphore.release();
        }
    }

    @Override
    public void onApplicationEvent(SubagentCompletionRegistry.SubagentFinishedEvent event) {
        if (event == null) {
            return;
        }
        release(event.parentTaskId());
    }
}
