package com.labex.labexagent.device;

import java.time.Duration;
import org.springframework.boot.context.properties.ConfigurationProperties;
import org.springframework.context.annotation.Configuration;

/**
 * 设备通道的可调参数（协议 §8、需求 NFR-SEC-04）。
 *
 * <p>集中在这里而不是散落在握手拦截器与心跳处理里：这些值共同决定
 * "什么时候判定一台设备离线"，散落之后无法回答"现在的离线阈值是多少"。
 */
@Configuration
@ConfigurationProperties(prefix = "labex-agent.device")
public class AgentDeviceProperties {

    /** 配对码有效期。5 分钟：够用户从网页抄到 daemon，又不足以被慢慢猜。 */
    private Duration pairCodeTtl = Duration.ofMinutes(5);

    /**
     * 单用户并发有效配对码上限。
     *
     * <p>3 而不是无限：配对码是"注册一台设备"的凭据，允许无限生成等于允许无限尝试。
     * 同时保留 3 个，是为了让用户换一台机器时不用先撤销上一台。
     */
    private int maxActivePairCodes = 3;

    /** 心跳间隔：daemon 每 30s 发一次 ping。 */
    private Duration heartbeatInterval = Duration.ofSeconds(30);

    /**
     * 离线判定阈值：90s 未收到心跳判离线（= 3 个心跳周期）。
     *
     * <p>为什么是 3 倍而不是 1.5 倍：单次心跳丢包不应该让设备"闪断"，
     * 而 UI 上的在线状态会直接影响用户是否点"同步到本地"。
     */
    private Duration offlineTtl = Duration.ofSeconds(90);

    /** session ticket 寿命（连接级凭据，仅内存）。 */
    private Duration sessionTicketTtl = Duration.ofHours(12);

    /** 协议兼容区间。区间外握手返回 PROTOCOL_OUT_OF_RANGE。 */
    private int protocolMin = 1;
    private int protocolMax = 1;

    /**
     * 单次握手允许的时钟偏差。
     *
     * <p>不用于拒绝连接（daemon 的时钟不可信，也不该被要求准确），
     * 只用于日志与"这台机器的时钟明显错了"的排障提示。
     */
    private Duration clockSkewTolerance = Duration.ofMinutes(5);

    public Duration getPairCodeTtl() {
        return pairCodeTtl;
    }

    public void setPairCodeTtl(Duration value) {
        this.pairCodeTtl = positive(value, Duration.ofMinutes(5));
    }

    public int getMaxActivePairCodes() {
        return maxActivePairCodes;
    }

    public void setMaxActivePairCodes(int value) {
        this.maxActivePairCodes = Math.max(1, Math.min(20, value));
    }

    public Duration getHeartbeatInterval() {
        return heartbeatInterval;
    }

    public void setHeartbeatInterval(Duration value) {
        this.heartbeatInterval = positive(value, Duration.ofSeconds(30));
    }

    public Duration getOfflineTtl() {
        return offlineTtl;
    }

    /**
     * 离线阈值不得小于两个心跳周期。
     *
     * <p>这不是防御性默认值：配成 10s 会让每次轻微丢包都判离线，
     * 而 UI 会把"离线"直接映射成"同步按钮不可用"。
     */
    public void setOfflineTtl(Duration value) {
        Duration candidate = positive(value, Duration.ofSeconds(90));
        Duration floor = heartbeatInterval.multipliedBy(2);
        this.offlineTtl = candidate.compareTo(floor) >= 0 ? candidate : floor;
    }

    public Duration getSessionTicketTtl() {
        return sessionTicketTtl;
    }

    public void setSessionTicketTtl(Duration value) {
        this.sessionTicketTtl = positive(value, Duration.ofHours(12));
    }

    public int getProtocolMin() {
        return protocolMin;
    }

    public void setProtocolMin(int value) {
        this.protocolMin = Math.max(1, value);
    }

    public int getProtocolMax() {
        return protocolMax;
    }

    public void setProtocolMax(int value) {
        this.protocolMax = Math.max(protocolMin, value);
    }

    public Duration getClockSkewTolerance() {
        return clockSkewTolerance;
    }

    public void setClockSkewTolerance(Duration value) {
        this.clockSkewTolerance = positive(value, Duration.ofMinutes(5));
    }

    /** 协议版本是否在兼容区间内。 */
    public boolean supportsProtocol(int version) {
        return version >= protocolMin && version <= protocolMax;
    }

    /** 配对码在库里存多久之后可以清理（有效期后再留一段时间便于排障）。 */
    public Duration pairCodeRetention() {
        return pairCodeTtl.plus(Duration.ofHours(1));
    }

    private static Duration positive(Duration value, Duration fallback) {
        return value == null || value.isNegative() || value.isZero() ? fallback : value;
    }
}
