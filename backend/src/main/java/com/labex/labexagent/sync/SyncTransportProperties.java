package com.labex.labexagent.sync;

import java.time.Duration;
import org.springframework.boot.context.properties.ConfigurationProperties;
import org.springframework.context.annotation.Configuration;

/**
 * 同步传输层的可调参数（design §3.1、FR-T-02a）。
 *
 * <p>集中在这里而不是散在服务里：这些值共同决定"一次下发走哪条通道"，
 * 散落之后无法回答"现在的阈值到底是多少"。
 *
 * <p>阈值前缀 {@code labex-agent.sync.transport}。
 */
@Configuration
@ConfigurationProperties(prefix = "labex-agent.sync.transport")
public class SyncTransportProperties {

    /**
     * 单消息硬上限。协议 §3 规定单消息 ≤ 256KB，**不可调高**：
     * 调高不会让任何客户端能收到更大的帧，只会让服务端先把超限消息发出去再被断开。
     */
    private long wssSingleFrameMaxBytes = 256L * 1024;

    /**
     * 超过此字节数改走独立 HTTP 下载。
     *
     * <p>定值依据是重组缓冲：分片重组必须同时持有整个包，4 MiB 是"内存可控"
     * 与"连接复用收益"的平衡点，不是"16 片"这个数字本身。
     */
    private long httpThresholdBytes = 4L * 1024 * 1024;

    /** 下载票据有效期。超时后必须重新申请，旧 URL 立即失效。 */
    private Duration downloadTicketTtl = Duration.ofMinutes(10);

    /**
     * 已物化包的保留时长。必须**大于**票据有效期：
     * 否则持票的 daemon 会在续传第 N 段时发现文件已被清理。
     */
    private Duration packageTtl = Duration.ofMinutes(30);

    /** 物化包的存放目录。与导出产物分开，避免清理策略互相影响。 */
    private String packageStorageDir = "D:/LabexAgent/uploads/exports/sync-packages";

    /**
     * 对外根地址，供 HTTP 通道签票使用（不含 {@code /api}）。
     *
     * <p>为空时用触发这次同步的请求推导（见 {@code SyncTriggerController.baseUrlOf}）。
     * 之所以还要一个配置项：daemon 主动 {@code sync.pull} 时（例如重连后自动对账）
     * 没有任何 HTTP 请求可供推导，此时必须有一个明确的外部地址，
     * 否则签出的 URL 会是后端自己看到的 {@code http://127.0.0.1:8080}。
     */
    private String publicBaseUrl = "";

    /** 单个包的大小上限。超过则在物化阶段失败，不产出半成品。 */
    private long maxPackageBytes = 256L * 1024 * 1024;

    public long getWssSingleFrameMaxBytes() {
        return wssSingleFrameMaxBytes;
    }

    /** 只允许调低：256 KB 是协议上限，调高会让服务端发出对端必然拒收的帧。 */
    public void setWssSingleFrameMaxBytes(long value) {
        this.wssSingleFrameMaxBytes = Math.max(1, Math.min(256L * 1024, value));
    }

    public long getHttpThresholdBytes() {
        return httpThresholdBytes;
    }

    /** 下界取单帧上限：阈值低于单帧上限会让"单帧可发"的载荷被迫走 HTTP。 */
    public void setHttpThresholdBytes(long value) {
        this.httpThresholdBytes = Math.max(wssSingleFrameMaxBytes, value);
    }

    public Duration getDownloadTicketTtl() {
        return downloadTicketTtl;
    }

    public void setDownloadTicketTtl(Duration value) {
        this.downloadTicketTtl = value == null || value.isNegative() || value.isZero()
                ? Duration.ofMinutes(10) : value;
    }

    public Duration getPackageTtl() {
        return packageTtl;
    }

    public void setPackageTtl(Duration value) {
        this.packageTtl = value == null || value.isNegative() || value.isZero()
                ? Duration.ofMinutes(30) : value;
    }

    public String getPackageStorageDir() {
        return packageStorageDir;
    }

    public void setPackageStorageDir(String value) {
        if (value != null && !value.isBlank()) {
            this.packageStorageDir = value;
        }
    }

    public long getMaxPackageBytes() {
        return maxPackageBytes;
    }

    public void setMaxPackageBytes(long value) {
        this.maxPackageBytes = Math.max(1024, value);
    }

    public String getPublicBaseUrl() {
        return publicBaseUrl;
    }

    /**
     * 对外根地址。可写成 {@code https://host} 或 {@code https://host/api}：
     * 末尾的 {@code /api} 会被去掉，因为签票时统一拼 {@code /api/sync/download/...}。
     */
    public void setPublicBaseUrl(String value) {
        if (value == null) {
            return;
        }
        String trimmed = value.trim();
        while (trimmed.endsWith("/")) {
            trimmed = trimmed.substring(0, trimmed.length() - 1);
        }
        if (trimmed.endsWith("/api")) {
            trimmed = trimmed.substring(0, trimmed.length() - 4);
        }
        this.publicBaseUrl = trimmed;
    }

    /**
     * 包的保留时长不足票据有效期时补齐。
     *
     * <p>这不是"防御性默认值"，而是两个独立可配项之间必须成立的关系：
     * 用户可以只改其中一个，改完得到的配置会让下载在第 N 段失败。
     */
    public Duration effectivePackageTtl() {
        return packageTtl.compareTo(downloadTicketTtl) >= 0 ? packageTtl : downloadTicketTtl;
    }

    /** 按载荷字节数选通道。边界取闭区间下沿：恰好等于单帧上限已不能单帧发送。 */
    public SyncChannel channelFor(long payloadBytes) {
        if (payloadBytes < wssSingleFrameMaxBytes) {
            return SyncChannel.WSS_SINGLE_FRAME;
        }
        if (payloadBytes <= httpThresholdBytes) {
            return SyncChannel.WSS_CHUNKED;
        }
        return SyncChannel.HTTP_DOWNLOAD;
    }
}
