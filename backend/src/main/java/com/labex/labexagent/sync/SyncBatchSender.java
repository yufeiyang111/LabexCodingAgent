package com.labex.labexagent.sync;

import com.labex.labexagent.device.DeviceMessageSender;
import java.util.Base64;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.stereotype.Service;

/**
 * 把一次下发推给 daemon（协议 §4.2、§4.3）。
 *
 * <p>三条通道的**信封形状不同，承载的字节相同**：单帧内联 base64、
 * 分片逐帧发送、HTTP 给票据。这个"同一份字节"是 S3 定下的约束，
 * 本类只把已经切好的东西发出去，不重新序列化。
 *
 * <h2>为什么先发 meta 再发分片</h2>
 *
 * <p>daemon 必须先知道"这一批有几片、整包哈希是多少"才能判断收齐与校验。
 * 把 total 塞进每一片也能做到，但每片已经贴到 256 KB 帧上限，
 * 多出的字节只能从载荷里扣。
 */
@Service
public class SyncBatchSender {

    private static final Logger log = LoggerFactory.getLogger(SyncBatchSender.class);

    private final DeviceMessageSender sender;
    private final SyncDownloadTicketService ticketService;

    public SyncBatchSender(DeviceMessageSender sender, SyncDownloadTicketService ticketService) {
        this.sender = sender;
        this.ticketService = ticketService;
    }

    /**
     * 发送一次下发。
     *
     * @param baseUrl 对外根地址，HTTP 通道签票要用；其它通道忽略
     * @return 是否全部写出。分片通道中途失败时已发出的片不回滚，daemon 按缺片重传。
     */
    public boolean deliver(String deviceId, String workspaceId,
                           SyncDeliveryService.Delivery delivery, String baseUrl) {
        Map<String, Object> meta = metaOf(workspaceId, delivery);
        String batchId = String.valueOf(meta.get("batch_id"));

        return switch (delivery.channel()) {
            case WSS_SINGLE_FRAME -> {
                Map<String, Object> body = new LinkedHashMap<>(meta);
                body.put("payload", Base64.getEncoder().encodeToString(delivery.payload()));
                yield sender.sendToDevice(deviceId, "sync.batch", batchId, body);
            }
            case WSS_CHUNKED -> sendChunks(deviceId, batchId, meta, delivery.chunks());
            case HTTP_DOWNLOAD -> {
                if (delivery.packageRef() == null) {
                    log.warn("SYNC_HTTP_DELIVERY_WITHOUT_PACKAGE workspaceId={}", workspaceId);
                    yield false;
                }
                Map<String, Object> body = new LinkedHashMap<>(meta);
                body.put("ticket", ticketService.issue(deviceId, delivery.projectId(),
                        delivery.packageRef(), baseUrl));
                yield sender.sendToDevice(deviceId, "sync.batch", batchId, body);
            }
        };
    }

    /**
     * 重发指定分片。
     *
     * <p>只重发缺的那几片：整批重传在 4 MB / 22 片的规模上要多传几十 MB，
     * 而缺片通常只有一两片。内容来自会话里保留的副本，不重新计算。
     */
    public boolean resend(String deviceId, String batchId, List<Integer> seqs, List<SyncChunk> chunks) {
        boolean ok = true;
        for (Integer seq : seqs) {
            if (seq == null || seq < 0 || seq >= chunks.size()) {
                log.warn("SYNC_CHUNK_RESEND_OUT_OF_RANGE batchId={} seq={}", batchId, seq);
                continue;
            }
            SyncChunk chunk = chunks.get(seq);
            ok &= sender.sendToDevice(deviceId, "sync.batch.chunk",
                    batchId + ":" + chunk.seq(), chunkPayload(chunk));
        }
        return ok;
    }

    private boolean sendChunks(String deviceId, String batchId, Map<String, Object> meta,
                               List<SyncChunk> chunks) {
        Map<String, Object> head = new LinkedHashMap<>(meta);
        head.put("total_chunks", chunks.size());
        if (!sender.sendToDevice(deviceId, "sync.batch", batchId, head)) {
            return false;
        }
        for (SyncChunk chunk : chunks) {
            if (!sender.sendToDevice(deviceId, "sync.batch.chunk",
                    batchId + ":" + chunk.seq(), chunkPayload(chunk))) {
                log.warn("SYNC_CHUNK_SEND_ABORTED batchId={} seq={}", batchId, chunk.seq());
                return false;
            }
        }
        return true;
    }

    /**
     * 信封字段。键名用 snake_case，与协议文档一致。
     *
     * <p>包内容本身仍是 camelCase（S3 定下的 {@code SyncBatchPackage} 线格式）：
     * 统一改动会同时打断已通过 S3 验证的 daemon 解析，两处命名在文档里分别标注。
     */
    private Map<String, Object> metaOf(String workspaceId, SyncDeliveryService.Delivery delivery) {
        Map<String, Object> meta = new LinkedHashMap<>();
        meta.put("workspace_id", workspaceId);
        meta.put("batch_id", delivery.chunks().isEmpty()
                ? SyncDeliveryService.batchIdOf(delivery.afterChangeSetId(), delivery.payloadBytes())
                : delivery.chunks().get(0).batchId());
        meta.put("channel", delivery.channel().name().toLowerCase().replace('_', '-'));
        meta.put("payload_bytes", delivery.payloadBytes());
        meta.put("file_count", delivery.fileCount());
        meta.put("after_change_set_id", delivery.afterChangeSetId());
        meta.put("package_hash", delivery.packageHash());
        // has_more 让 daemon 知道"还有下一页"。没有它，daemon 只在收到 sync.notify
        // 时才拉一次，而一次 notify 只推进一页——超过 limit 的项目会永远差最后一截。
        meta.put("has_more", delivery.hasMore());
        Map<String, Object> cursor = new LinkedHashMap<>();
        cursor.put("after_change_set_id", delivery.nextCursor().afterChangeSetId());
        cursor.put("tail_update_time", delivery.nextCursor().tailUpdateTime());
        cursor.put("tail_change_id", delivery.nextCursor().tailChangeId());
        meta.put("next_cursor", cursor);
        return meta;
    }

    private Map<String, Object> chunkPayload(SyncChunk chunk) {
        Map<String, Object> body = new LinkedHashMap<>();
        body.put("workspace_id", chunk.workspaceId());
        body.put("batch_id", chunk.batchId());
        body.put("seq", chunk.seq());
        body.put("total", chunk.total());
        body.put("data", chunk.data());
        body.put("checksum", chunk.checksum());
        return body;
    }
}
