package com.labex.entity;

import com.baomidou.mybatisplus.annotation.IdType;
import com.baomidou.mybatisplus.annotation.TableField;
import com.baomidou.mybatisplus.annotation.TableId;
import com.baomidou.mybatisplus.annotation.TableName;
import java.time.LocalDateTime;

/**
 * 设备配对码（一次性握手）。
 *
 * <p>{@code code_hash} 存 SHA-256 而不是明文：明文落库后，任何能读这张表的人
 * 都拿到了"注册一台设备"的能力。码本身 8 位、5 分钟、单次使用，
 * 搜索空间与有效期共同把暴力尝试压到不可行。
 */
@TableName(value = "t_agent_device_pair_code")
public class AgentDevicePairCode {

    @TableId(value = "id", type = IdType.AUTO)
    private Long id;
    @TableField(value = "user_id")
    private Integer userId;
    @TableField(value = "code_hash")
    private String codeHash;
    @TableField(value = "expires_at")
    private LocalDateTime expiresAt;
    @TableField(value = "used_at")
    private LocalDateTime usedAt;
    @TableField(value = "created_at")
    private LocalDateTime createdAt;

    public Long getId() {
        return id;
    }

    public void setId(Long value) {
        id = value;
    }

    public Integer getUserId() {
        return userId;
    }

    public void setUserId(Integer value) {
        userId = value;
    }

    public String getCodeHash() {
        return codeHash;
    }

    public void setCodeHash(String value) {
        codeHash = value;
    }

    public LocalDateTime getExpiresAt() {
        return expiresAt;
    }

    public void setExpiresAt(LocalDateTime value) {
        expiresAt = value;
    }

    public LocalDateTime getUsedAt() {
        return usedAt;
    }

    public void setUsedAt(LocalDateTime value) {
        usedAt = value;
    }

    public LocalDateTime getCreatedAt() {
        return createdAt;
    }

    public void setCreatedAt(LocalDateTime value) {
        createdAt = value;
    }
}
