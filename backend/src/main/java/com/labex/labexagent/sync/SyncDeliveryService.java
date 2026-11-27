package com.labex.labexagent.sync;

import java.io.UncheckedIOException;
import java.util.List;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.stereotype.Service;

/**
 * 一次同步下发的编排：读 B1 供给 → 序列化 → 按字节数选通道 → 产出该通道的载荷。
 *
 * <p><b>本类只做"怎么传"，不做"传什么"</b>：内容来自 {@link AgentSyncFeedService}，
 * 那是 B1 的唯一投影；这里不查库、不拼业务字段、不判断冲突。
 *
 * <p>三条通道的选择依据是**同一份序列化字节的长度**：如果用"文件数"或"阶段"
 * 估算再据此选通道，就会出现"按 A 选通道、发 B"的偏差，而偏差只在大项目上暴露。
 */
@Service
public class SyncDeliveryService {

    private static final Logger log = LoggerFactory.getLogger(SyncDeliveryService.class);

    /**
     * 一次下发的完整结果：通道 + 该通道要发的东西 + 用于回报的游标。
     *
     * <p>{@code nextCursor} 在信封里而不在 {@code payload} 里：游标含
     * "请求时刻 − 重叠窗口"，每次请求都不同；放进被哈希的内容会让同一份内容
     * 每次产出不同字节，内容寻址失效（实测连点六次得到六个 8.89 MB 副本）。
     *
     * <p>{@code packageHash} 对三条通道都是同一份序列化字节的 SHA-256：
     * WSS 通道由 daemon 拼完自己算，HTTP 通道由票据携带。让两端用同一个值比对，
     * 是为了让"收齐了但内容被改过"在所有通道上表现为同一种失败。
     */
    public record Delivery(SyncChannel channel, byte[] payload, List<SyncChunk> chunks,
                           SyncPackageService.MaterializedPackage packageRef,
                           long payloadBytes, long afterChangeSetId, int fileCount,
                           int projectId, String packageHash, boolean hasMore, Cursor nextCursor) {
    }

    /** 续拉游标，语义与 B1 完全一致：两条进度线分别回传。 */
    public record Cursor(long afterChangeSetId, String tailUpdateTime, String tailChangeId) {
    }

    private final AgentSyncFeedService feedService;
    private final SyncPackageService packageService;
    private final SyncTransportProperties properties;

    public SyncDeliveryService(AgentSyncFeedService feedService,
                               SyncPackageService packageService,
                               SyncTransportProperties properties) {
        this.feedService = feedService;
        this.packageService = packageService;
        this.properties = properties;
    }

    /**
     * 为一个项目准备一次下发。
     *
     * @param studentId        归属校验
     * @param projectId        workspace 标识（本项目里 workspace 即 project）
     * @param workspaceId      对外契约里的 workspace 标识，当前与 projectId 同源
     * @param afterChangeSetId 已应用游标
     * @param tailUpdateTime   尾巴扫描续拉点
     * @param tailChangeId     尾巴扫描 tie-breaker
     * @param limit            期望的 change-set 条数
     */
    public Delivery prepare(Integer studentId, Integer projectId, String workspaceId,
                            Long afterChangeSetId, String tailUpdateTime, String tailChangeId,
                            Integer limit) {
        AgentSyncFeed feed = feedService.fetch(studentId, projectId, afterChangeSetId,
                tailUpdateTime, tailChangeId, limit);
        SyncBatchPackage payload = SyncBatchPackage.of(workspaceId, projectId, feed);
        byte[] bytes = packageService.serialize(payload);
        SyncChannel channel = properties.channelFor(bytes.length);
        long after = payload.afterChangeSetId();
        Cursor cursor = feed.nextCursor() == null
                ? new Cursor(after, null, "")
                : new Cursor(after, feed.nextCursor().tailUpdateTime(),
                        feed.nextCursor().tailChangeId());

        log.info("SYNC_DELIVERY_PREPARED projectId={} channel={} bytes={} changeSets={} files={} afterChangeSetId={}",
                projectId, channel, bytes.length, payload.changeSets().size(),
                payload.fileCount(), after);

        String packageHash = SyncPackageService.sha256(bytes);
        boolean hasMore = payload.hasMore();
        return switch (channel) {
            case WSS_SINGLE_FRAME -> new Delivery(channel, bytes, List.of(), null,
                    bytes.length, after, payload.fileCount(), projectId, packageHash, hasMore, cursor);
            case WSS_CHUNKED -> new Delivery(channel, null,
                    SyncChunkCodec.split(workspaceId, batchIdOf(after, bytes.length), bytes,
                            properties.getWssSingleFrameMaxBytes()),
                    null, bytes.length, after, payload.fileCount(), projectId, packageHash, hasMore, cursor);
            case HTTP_DOWNLOAD -> {
                SyncPackageService.MaterializedPackage materialized = packageService.materialize(bytes);
                yield new Delivery(channel, null, List.of(), materialized,
                        bytes.length, after, payload.fileCount(), projectId, packageHash, hasMore, cursor);
            }
        };
    }

    /** 构造不推进游标、零变更的空单帧载具（用于忽略已关闭 L2 的在途自动通知而不让对端挂死）。 */
    public Delivery emptyDelivery(Integer projectId, String workspaceId, long currentCursor,
                                  String tailUpdateTime, String tailChangeId) {
        long safeCursor = Math.max(0L, currentCursor);
        AgentSyncFeed emptyFeed = new AgentSyncFeed(
                List.of(), List.of(),
                new AgentSyncFeed.Cursor(safeCursor, tailUpdateTime, tailChangeId == null ? "" : tailChangeId),
                false, false, false);
        SyncBatchPackage payload = SyncBatchPackage.of(workspaceId, projectId, emptyFeed);
        byte[] bytes = packageService.serialize(payload);
        Cursor cursor = new Cursor(safeCursor, tailUpdateTime, tailChangeId == null ? "" : tailChangeId);
        return new Delivery(SyncChannel.WSS_SINGLE_FRAME, bytes, List.of(), null,
                bytes.length, safeCursor, 0, projectId, SyncPackageService.sha256(bytes), false, cursor);
    }

    /**
     * 批次标识。
     *
     * <p>用 {@code cursor-size} 而不是随机值：同一游标重复触发会得到同一个 batch_id，
     * daemon 重连后重发未确认的分片仍能落进同一个重组槽位。随机 batch_id 会让
     * 每次重试都新开一个槽位，分片永远拼不起来。
     */
    static String batchIdOf(long afterChangeSetId, long payloadBytes) {
        return "cs" + afterChangeSetId + "-" + payloadBytes;
    }

    /** 供测试与诊断：当前阈值。 */
    public SyncTransportProperties properties() {
        return properties;
    }

    /**
     * 同一份字节的包哈希。
     *
     * <p>WSS 通道没有票据，哈希只能随 meta 下发；HTTP 通道由票据携带。
     * 两条路径必须给出同一个值，否则"同一批内容"在两条通道上会得到不同的校验结论。
     */
    static String packageHashOf(Delivery delivery) {
        return delivery.packageHash();
    }

    /** 把序列化异常转成显式失败，避免 Controller 拿到 null 字节数组。 */
    static byte[] requireBytes(byte[] bytes) {
        if (bytes == null) {
            throw new UncheckedIOException(new java.io.IOException("sync package serialized to null"));
        }
        return bytes;
    }
}
