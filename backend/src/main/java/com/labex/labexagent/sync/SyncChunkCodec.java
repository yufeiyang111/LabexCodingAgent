package com.labex.labexagent.sync;

import java.util.ArrayList;
import java.util.Base64;
import java.util.List;

/**
 * 把序列化后的载荷切成 WSS 可承载的分片（FR-T-02a 的 256 KB – 4 MB 段）。
 *
 * <p><b>为什么不能"每片 256 KiB"</b>：分片帧是 JSON 文本帧，数据字段必须 base64，
 * 膨胀 4/3。256 KiB 原始字节编码后是 341 KiB，单片就已经超过 256 KB 的帧上限。
 * 正确算法是先扣掉信封开销，再按膨胀比折回，并向下取整到 3 的倍数使 base64 无填充。
 *
 * <p>这个算术错误只在真实大载荷上才会暴露，而它一旦上线，
 * 每一片都会在发送时被对端拒收——所以它在编码时就该被固定下来。
 */
public final class SyncChunkCodec {

    /** 分片帧的信封与字段开销上界：id/type/ts/idempotency_key + workspace_id/batch_id/seq/total/checksum。 */
    static final long FRAME_OVERHEAD_BYTES = 1024;

    private SyncChunkCodec() {
    }

    /** 一片可承载的原始字节数。 */
    public static long chunkPayloadBytes(long frameLimitBytes) {
        long budget = frameLimitBytes - FRAME_OVERHEAD_BYTES;
        if (budget <= 0) {
            return 0;
        }
        return budget / 4 * 3;
    }

    /** 片数；0 字节返回 0。 */
    public static int chunkCount(int payloadBytes, long frameLimitBytes) {
        long chunk = chunkPayloadBytes(frameLimitBytes);
        if (payloadBytes <= 0 || chunk <= 0) {
            return 0;
        }
        return (int) ((payloadBytes + chunk - 1) / chunk);
    }

    /**
     * 切分。
     *
     * <p>空载荷也产出 1 片：{@code total=0} 无法判断"是否收齐"，比空包更难处理。
     * 空包本身是合法结果（本次没有新变更），不是错误。
     */
    public static List<SyncChunk> split(String workspaceId, String batchId, byte[] payload,
                                        long frameLimitBytes) {
        long chunkBytes = chunkPayloadBytes(frameLimitBytes);
        if (chunkBytes <= 0) {
            throw new IllegalStateException("sync frame limit " + frameLimitBytes
                    + " leaves no room for chunk payload");
        }
        if (payload.length == 0) {
            return List.of(new SyncChunk(workspaceId, batchId, 0, 1, "", checksum(new byte[0])));
        }
        int total = chunkCount(payload.length, frameLimitBytes);
        List<SyncChunk> chunks = new ArrayList<>(total);
        for (int seq = 0; seq < total; seq++) {
            int start = (int) (seq * chunkBytes);
            int end = (int) Math.min(payload.length, start + chunkBytes);
            byte[] part = new byte[end - start];
            System.arraycopy(payload, start, part, 0, part.length);
            chunks.add(new SyncChunk(workspaceId, batchId, seq, total,
                    Base64.getEncoder().encodeToString(part), checksum(part)));
        }
        return chunks;
    }

    /** 分片级校验和：只用于"这一片是不是同一份数据"，不承担安全职责。 */
    static String checksum(byte[] part) {
        java.util.zip.CRC32 crc = new java.util.zip.CRC32();
        crc.update(part);
        return String.format("%08x", crc.getValue());
    }
}
