package com.labex.entity;

import com.baomidou.mybatisplus.annotation.TableField;
import com.baomidou.mybatisplus.annotation.TableName;
import java.time.LocalDateTime;

/**
 * 设备在某 workspace 上的同步游标（《数据设计》§2.5）。
 *
 * <p>这张表同时承担两件事，因为它们描述的是同一个事实：
 * <b>这台设备同步这个 workspace，同步到哪了</b>。
 * <ul>
 *   <li>绑定关系：有行的 (device_id, project_id) 就是"这台设备负责这个 workspace"；</li>
 *   <li>应用进度：{@code applied_cursor} 是 {@code sync.applied} 回报的游标。</li>
 * </ul>
 *
 * <p>拆成两张表会出现"绑定了但没游标"与"有游标但没绑定"两种要额外解释的中间态，
 * 而它们在图上的含义完全一样。
 *
 * <p><b>主键是复合的</b>：(device_id, project_id)。MyBatis-Plus 的
 * {@code updateById}/{@code deleteById} 只认单列主键，所以本表一律走条件更新
 * （见 {@code SyncWorkspaceBindingService}），不要用按 id 的方法。
 */
@TableName(value = "t_agent_device_sync_cursor")
public class AgentDeviceSyncCursor {

    @TableField(value = "device_id")
    private String deviceId;
    @TableField(value = "project_id")
    private Integer projectId;
    @TableField(value = "applied_cursor")
    private Long appliedCursor;
    @TableField(value = "last_pull_at")
    private LocalDateTime lastPullAt;
    @TableField(value = "last_apply_at")
    private LocalDateTime lastApplyAt;
    @TableField(value = "conflict_count")
    private Integer conflictCount;
    @TableField(value = "updated_at")
    private LocalDateTime updatedAt;

    public String getDeviceId() {
        return deviceId;
    }

    public void setDeviceId(String value) {
        deviceId = value;
    }

    public Integer getProjectId() {
        return projectId;
    }

    public void setProjectId(Integer value) {
        projectId = value;
    }

    public Long getAppliedCursor() {
        return appliedCursor;
    }

    public void setAppliedCursor(Long value) {
        appliedCursor = value;
    }

    public LocalDateTime getLastPullAt() {
        return lastPullAt;
    }

    public void setLastPullAt(LocalDateTime value) {
        lastPullAt = value;
    }

    public LocalDateTime getLastApplyAt() {
        return lastApplyAt;
    }

    public void setLastApplyAt(LocalDateTime value) {
        lastApplyAt = value;
    }

    public Integer getConflictCount() {
        return conflictCount;
    }

    public void setConflictCount(Integer value) {
        conflictCount = value;
    }

    public LocalDateTime getUpdatedAt() {
        return updatedAt;
    }

    public void setUpdatedAt(LocalDateTime value) {
        updatedAt = value;
    }
}
