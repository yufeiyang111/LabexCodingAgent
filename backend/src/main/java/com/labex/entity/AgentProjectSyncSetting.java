package com.labex.entity;

import com.baomidou.mybatisplus.annotation.IdType;
import com.baomidou.mybatisplus.annotation.TableField;
import com.baomidou.mybatisplus.annotation.TableId;
import com.baomidou.mybatisplus.annotation.TableName;
import java.time.LocalDateTime;

/**
 * 项目维度的桌面端同步档位与自动降级状态（FR-T-04）。
 *
 * <p>独立建表而非拼进 {@code t_student_project}，避免把桌面端同步失败计数和
 * 自动降级原因耦合到核心项目实体；档位由云端统一持有，设备离线时云端仍可决定是否入队。
 */
@TableName(value = "t_agent_project_sync_setting")
public class AgentProjectSyncSetting {

    @TableId(value = "project_id", type = IdType.INPUT)
    private Integer projectId;

    @TableField(value = "user_id")
    private Integer userId;

    @TableField(value = "sync_tier")
    private String syncTier;

    @TableField(value = "consecutive_failures")
    private Integer consecutiveFailures;

    @TableField(value = "last_auto_sync_error")
    private String lastAutoSyncError;

    @TableField(value = "downgraded_at")
    private LocalDateTime downgradedAt;

    /**
     * 用户为该 workspace 显式指定的目标设备（FR-T-09「切换活跃设备需显式操作」）。
     *
     * <p>null 表示未指定，此时 {@code SyncWorkspaceService.resolveTargetDevice}
     * 沿用原有的自动解析（粘住有游标的设备 → 最近绑定的在线设备 → 排队）。
     * 存 deviceId 而不是自增主键：设备吊销后重建不应把选择漂移到另一台机器。
     */
    @TableField(value = "target_device_id")
    private String targetDeviceId;

    @TableField(value = "updated_at")
    private LocalDateTime updatedAt;

    public Integer getProjectId() {
        return projectId;
    }

    public void setProjectId(Integer value) {
        this.projectId = value;
    }

    public Integer getUserId() {
        return userId;
    }

    public void setUserId(Integer value) {
        this.userId = value;
    }

    public String getSyncTier() {
        return syncTier;
    }

    public void setSyncTier(String value) {
        this.syncTier = value;
    }

    public Integer getConsecutiveFailures() {
        return consecutiveFailures;
    }

    public void setConsecutiveFailures(Integer value) {
        this.consecutiveFailures = value;
    }

    public String getLastAutoSyncError() {
        return lastAutoSyncError;
    }

    public void setLastAutoSyncError(String value) {
        this.lastAutoSyncError = value;
    }

    public LocalDateTime getDowngradedAt() {
        return downgradedAt;
    }

    public void setDowngradedAt(LocalDateTime value) {
        this.downgradedAt = value;
    }

    public String getTargetDeviceId() {
        return targetDeviceId;
    }

    public void setTargetDeviceId(String value) {
        this.targetDeviceId = value;
    }

    public LocalDateTime getUpdatedAt() {
        return updatedAt;
    }

    public void setUpdatedAt(LocalDateTime value) {
        this.updatedAt = value;
    }
}
