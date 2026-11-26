package com.labex.mapper;

import com.baomidou.mybatisplus.core.mapper.BaseMapper;
import com.labex.entity.AgentTask;
import java.time.LocalDateTime;
import java.util.List;
import java.util.Map;
import org.apache.ibatis.annotations.Mapper;
import org.apache.ibatis.annotations.Param;
import org.apache.ibatis.annotations.Select;

@Mapper
public interface AgentTaskMapper extends BaseMapper<AgentTask> {
    @Select("SELECT * FROM t_agent_task WHERE task_id = #{taskId} FOR UPDATE")
    AgentTask selectByTaskIdForUpdate(@Param("taskId") Long taskId);

    /**
     * 周期 reconciler 的候选集：只挑选非终态、且当前没有任何活动 execution lease 的任务。
     * 带租约的等待态（waiting_workspace/waiting_environment）由各自的专属恢复调度器续期，
     * 这里仅负责发现；waiting_approval/waiting_user 的交互任务不在候选集内。
     *
     * <p>谓词必须与 claim CAS（AgentRunLifecycleService.claimRecovery/claimDispatch）对齐：
     * CAS 只在 owner 为 NULL 或租约已过期时接受 claim，空字符串 owner 被视为真实 owner，
     * 因此候选集也不能把 execution_owner = '' 当作无租约，只能等其租约实际过期。
     *
     * <p>排序必须可推进：遗留的 waiting_environment / waiting_workspace 会永久留在候选集里
     * （等待态不会被 takeover 改变状态），若按 task_id 升序取批，积压一多就会把真正需要
     * 接管的 running/recovering 任务挤出批次，形成饥饿。因此先按"需要接管"优先排序，
     * 再按租约过期时间从旧到新，保证每轮都在推进最久未处理的任务。
     */
    @Select("SELECT * FROM t_agent_task "
            + "WHERE status IN ('queued', 'preparing', 'running', 'recovering', "
            + "'waiting_workspace', 'waiting_environment') "
            + "AND (execution_owner IS NULL OR execution_lease_expires_at IS NULL "
            + "OR execution_lease_expires_at <= #{now}) "
            + "ORDER BY CASE status "
            + "WHEN 'recovering' THEN 0 WHEN 'running' THEN 1 WHEN 'preparing' THEN 2 "
            + "WHEN 'queued' THEN 3 ELSE 4 END, "
            + "execution_lease_expires_at ASC, task_id ASC "
            + "LIMIT #{batchSize}")
    List<AgentTask> selectExpiredLeaseCandidates(@Param("now") LocalDateTime now,
                                                 @Param("batchSize") int batchSize);

    /** 只读：按状态统计任务数量（运维指标低频采样用）。 */
    @Select("SELECT status AS status_value, COUNT(*) AS count_value FROM t_agent_task GROUP BY status")
    List<Map<String, Object>> selectStatusCounts();
}
