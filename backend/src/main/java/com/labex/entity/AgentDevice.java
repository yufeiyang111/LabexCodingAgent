package com.labex.entity;

import com.baomidou.mybatisplus.annotation.IdType;
import com.baomidou.mybatisplus.annotation.TableField;
import com.baomidou.mybatisplus.annotation.TableId;
import com.baomidou.mybatisplus.annotation.TableName;
import java.time.LocalDateTime;

/**
 * 云本混合设备注册表（《数据设计》§2.1）。
 *
 * <p>归属列是 {@code user_id}（与 {@code t_user.user_id} 同型），不是 {@code student_id}：
 * 前者是账号，后者是历史命名。代码里仍沿用 {@code studentId} 变量名，但落到本表的一律是
 * 用户 id。
 *
 * <p><b>凭据只存哈希</b>：{@code refresh_token_hash} 是 refresh token 的 SHA-256。
 * 明文只在 {@code POST /devices/register} 的响应里出现一次，之后任何查询都拿不回来——
 * 这是"库被读走也无法冒充设备"的唯一保证。
 */
@TableName(value = "t_agent_device")
public class AgentDevice {

    @TableId(value = "id", type = IdType.AUTO)
    private Long id;
    @TableField(value = "device_id")
    private String deviceId;
    @TableField(value = "user_id")
    private Integer userId;
    @TableField(value = "device_name")
    private String deviceName;
    @TableField(value = "os")
    private String os;
    @TableField(value = "os_version")
    private String osVersion;
    @TableField(value = "hostname")
    private String hostname;
    @TableField(value = "pubkey_fingerprint")
    private String pubkeyFingerprint;
    @TableField(value = "refresh_token_hash")
    private String refreshTokenHash;
    /** pending / active / revoked。只有 active 能换取 session ticket。 */
    @TableField(value = "status")
    private String status;
    @TableField(value = "daemon_version")
    private String daemonVersion;
    @TableField(value = "last_seen_at")
    private LocalDateTime lastSeenAt;
    @TableField(value = "bound_at")
    private LocalDateTime boundAt;
    @TableField(value = "confirmed_at")
    private LocalDateTime confirmedAt;
    @TableField(value = "revoked_at")
    private LocalDateTime revokedAt;
    @TableField(value = "revoke_reason")
    private String revokeReason;

    public Long getId() {
        return id;
    }

    public void setId(Long value) {
        id = value;
    }

    public String getDeviceId() {
        return deviceId;
    }

    public void setDeviceId(String value) {
        deviceId = value;
    }

    public Integer getUserId() {
        return userId;
    }

    public void setUserId(Integer value) {
        userId = value;
    }

    public String getDeviceName() {
        return deviceName;
    }

    public void setDeviceName(String value) {
        deviceName = value;
    }

    public String getOs() {
        return os;
    }

    public void setOs(String value) {
        os = value;
    }

    public String getOsVersion() {
        return osVersion;
    }

    public void setOsVersion(String value) {
        osVersion = value;
    }

    public String getHostname() {
        return hostname;
    }

    public void setHostname(String value) {
        hostname = value;
    }

    public String getPubkeyFingerprint() {
        return pubkeyFingerprint;
    }

    public void setPubkeyFingerprint(String value) {
        pubkeyFingerprint = value;
    }

    public String getRefreshTokenHash() {
        return refreshTokenHash;
    }

    public void setRefreshTokenHash(String value) {
        refreshTokenHash = value;
    }

    public String getStatus() {
        return status;
    }

    public void setStatus(String value) {
        status = value;
    }

    public String getDaemonVersion() {
        return daemonVersion;
    }

    public void setDaemonVersion(String value) {
        daemonVersion = value;
    }

    public LocalDateTime getLastSeenAt() {
        return lastSeenAt;
    }

    public void setLastSeenAt(LocalDateTime value) {
        lastSeenAt = value;
    }

    public LocalDateTime getBoundAt() {
        return boundAt;
    }

    public void setBoundAt(LocalDateTime value) {
        boundAt = value;
    }

    public LocalDateTime getConfirmedAt() {
        return confirmedAt;
    }

    public void setConfirmedAt(LocalDateTime value) {
        confirmedAt = value;
    }

    public LocalDateTime getRevokedAt() {
        return revokedAt;
    }

    public void setRevokedAt(LocalDateTime value) {
        revokedAt = value;
    }

    public String getRevokeReason() {
        return revokeReason;
    }

    public void setRevokeReason(String value) {
        revokeReason = value;
    }
}
