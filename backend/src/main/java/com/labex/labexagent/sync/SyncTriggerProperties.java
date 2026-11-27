package com.labex.labexagent.sync;

import java.time.Duration;
import org.springframework.boot.context.properties.ConfigurationProperties;
import org.springframework.context.annotation.Configuration;

/**
 * 触发链路的时间与队列上限（FR-T-05、FR-T-06、FR-T-07）。
 *
 * <p>集中在这里的原因：这些值共同回答"一次同步算不算还活着"。
 * 散落在 service 里之后，{@code status} 端点、超时判定和队列清理会各自
 * 用不同的数字，用户看到的状态就会自相矛盾。
 *
 * <p>阈值前缀 {@code labex-agent.sync.trigger}。
 */
@Configuration
@ConfigurationProperties(prefix = "labex-agent.sync.trigger")
public class SyncTriggerProperties {

    /**
     * {@code sync.notify} 投递到 {@code sync.pull} 的上限（FR-T-06）。
     *
     * <p>30 秒而不是 10 秒：协议里"notify 投递超时 10 s"指的是把消息写进连接的
     * 动作本身，它几乎不会失败；真正需要等的是 daemon 收到通知后发回 pull。
     * 弱网下 daemon 的读循环可能被前一条大消息阻塞，10 秒会误判。
     */
    private Duration pullTimeout = Duration.ofSeconds(30);

    /**
     * 从收到 {@code sync.pull} 到 {@code sync.applied} 的上限。
     *
     * <p>定这个值必须有依据：写盘阶段按文件数计（S0 实测 73 文件 1.3 s，
     * 2,000 文件约 10 s），再加上大项目 44 MB 的 HTTP 下载（S3 实测约 30 s 量级）。
     * 120 秒覆盖"上千文件 + 几十 MB"的合成场景；超过它说明 daemon 卡住或掉线，
     * 继续显示"同步中"只会让用户一直等。
     */
    private Duration applyTimeout = Duration.ofSeconds(120);

    /**
     * 离线队列保留期（FR-T-05、Q-06）：7 天，与 B1 供给的保留策略对齐。
     *
     * <p>过期的排队项直接丢弃并记日志：daemon 上线后会用自己的游标全量对账，
     * 队列只是"提醒"，不是数据源。
     */
    private Duration offlineQueueTtl = Duration.ofDays(7);

    /**
     * 单设备离线队列长度上限。
     *
     * <p>队列按 project 去重（同一项目只保留最新一条通知），所以 16 已经覆盖
     * "一个人有十几个项目"的规模；超出说明调用方在异常刷接口，拒绝比无限增长好。
     */
    private int maxQueuedPerDevice = 16;

    /** 同步会话在内存里保留多久（用于 status 查询与排障）。 */
    private Duration sessionRetention = Duration.ofMinutes(30);

    /** 超时会话扫描调度间隔（毫秒）。 */
    private long timeoutScanIntervalMs = 5000L;

    /**
     * L2 自动同步连续失败达到该次数后自动降级为 L1 手动模式（FR-T-04）。
     *
     * <p>绝不静默无限重试：3 次既能容忍单次网络抖动后下次新变更再试，也能及时收敛问题。
     */
    private int autoSyncMaxConsecutiveFailures = 3;

    public Duration getPullTimeout() {
        return pullTimeout;
    }

    public void setPullTimeout(Duration value) {
        this.pullTimeout = positive(value, Duration.ofSeconds(30));
    }

    public Duration getApplyTimeout() {
        return applyTimeout;
    }

    public void setApplyTimeout(Duration value) {
        this.applyTimeout = positive(value, Duration.ofSeconds(120));
    }

    public Duration getOfflineQueueTtl() {
        return offlineQueueTtl;
    }

    public void setOfflineQueueTtl(Duration value) {
        this.offlineQueueTtl = positive(value, Duration.ofDays(7));
    }

    public int getMaxQueuedPerDevice() {
        return maxQueuedPerDevice;
    }

    public void setMaxQueuedPerDevice(int value) {
        this.maxQueuedPerDevice = Math.max(1, Math.min(128, value));
    }

    public Duration getSessionRetention() {
        return sessionRetention;
    }

    public void setSessionRetention(Duration value) {
        this.sessionRetention = positive(value, Duration.ofMinutes(30));
    }

    public long getTimeoutScanIntervalMs() {
        return timeoutScanIntervalMs;
    }

    public void setTimeoutScanIntervalMs(long value) {
        this.timeoutScanIntervalMs = value <= 0 ? 5000L : value;
    }

    public int getAutoSyncMaxConsecutiveFailures() {
        return autoSyncMaxConsecutiveFailures;
    }

    public void setAutoSyncMaxConsecutiveFailures(int value) {
        this.autoSyncMaxConsecutiveFailures = Math.max(1, Math.min(20, value));
    }

    private static Duration positive(Duration value, Duration fallback) {
        return value == null || value.isNegative() || value.isZero() ? fallback : value;
    }
}
