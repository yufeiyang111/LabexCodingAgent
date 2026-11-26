package com.labex.labexagent.sync;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;

import com.fasterxml.jackson.databind.ObjectMapper;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Base64;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** 传输层：通道分流、分片编码、包物化。 */
class SyncTransportLayerTest {

    private SyncTransportProperties properties(String storageDir) {
        SyncTransportProperties properties = new SyncTransportProperties();
        properties.setPackageStorageDir(storageDir);
        return properties;
    }

    // ─── 通道分流 ───

    @Test
    void channelFollowsPayloadBytesNotPhase() {
        SyncTransportProperties properties = properties("ignored");
        assertEquals(SyncChannel.WSS_SINGLE_FRAME, properties.channelFor(0));
        assertEquals(SyncChannel.WSS_SINGLE_FRAME, properties.channelFor(256 * 1024 - 1));
        // 恰好等于单帧上限已经不能单帧发送。
        assertEquals(SyncChannel.WSS_CHUNKED, properties.channelFor(256 * 1024));
        assertEquals(SyncChannel.WSS_CHUNKED, properties.channelFor(1024 * 1024));
        assertEquals(SyncChannel.WSS_CHUNKED, properties.channelFor(4 * 1024 * 1024));
        assertEquals(SyncChannel.HTTP_DOWNLOAD, properties.channelFor(4 * 1024 * 1024 + 1));
    }

    @Test
    void singleFrameLimitCannotBeRaisedAboveProtocolCap() {
        SyncTransportProperties properties = properties("ignored");
        properties.setWssSingleFrameMaxBytes(8 * 1024 * 1024);
        assertEquals(256 * 1024, properties.getWssSingleFrameMaxBytes(),
                "协议上限不可调高：调高只会让服务端发出对端必然拒收的帧");
    }

    @Test
    void httpThresholdCannotFallBelowSingleFrameLimit() {
        SyncTransportProperties properties = properties("ignored");
        properties.setHttpThresholdBytes(1024);
        assertEquals(256 * 1024, properties.getHttpThresholdBytes(),
                "阈值低于单帧上限会让本可单帧发送的载荷被迫走 HTTP");
    }

    // ─── 分片编码 ───

    /**
     * 这是协议里最容易算错的一处：256 KiB 原始字节 base64 后是 341 KiB，
     * 单片就超过 256 KB 帧上限。如果按"每片 256 KiB"切分，每一片都会发不出去。
     */
    @Test
    void chunkPayloadIsDerivedFromBase64Expansion() {
        long frameLimit = 256 * 1024;
        long chunk = SyncChunkCodec.chunkPayloadBytes(frameLimit);
        assertTrue(chunk < frameLimit, "chunk payload must be smaller than the frame limit");
        long encoded = (chunk + 2) / 3 * 4;
        assertTrue(encoded + SyncChunkCodec.FRAME_OVERHEAD_BYTES <= frameLimit,
                "base64 of " + chunk + " bytes is " + encoded + " bytes; plus envelope it must fit "
                        + frameLimit);
    }

    @Test
    void splitThenJoinRoundTripsEveryByte() {
        byte[] payload = new byte[900 * 1024];
        for (int i = 0; i < payload.length; i++) {
            payload[i] = (byte) (i * 37 + 11);
        }
        List<SyncChunk> chunks = SyncChunkCodec.split("ws", "b1", payload, 256 * 1024);
        assertTrue(chunks.size() >= 4, "900 KiB should need several chunks, got " + chunks.size());
        byte[] joined = new byte[payload.length];
        int offset = 0;
        for (SyncChunk chunk : chunks) {
            byte[] part = Base64.getDecoder().decode(chunk.data());
            System.arraycopy(part, 0, joined, offset, part.length);
            offset += part.length;
        }
        assertEquals(payload.length, offset);
        assertArrayEquals(payload, joined);
    }

    @Test
    void emptyPayloadStillProducesOneChunk() {
        List<SyncChunk> chunks = SyncChunkCodec.split("ws", "b1", new byte[0], 256 * 1024);
        assertEquals(1, chunks.size(), "total=0 cannot be judged as complete");
        assertEquals(0, chunks.get(0).seq());
        assertEquals(1, chunks.get(0).total());
        assertEquals("", chunks.get(0).data());
    }

    @Test
    void chunkCountMatchesSplitSize() {
        for (int size : new int[]{1, 1000, 256 * 1024, 1024 * 1024, 4 * 1024 * 1024}) {
            byte[] payload = new byte[size];
            List<SyncChunk> chunks = SyncChunkCodec.split("ws", "b1", payload, 256 * 1024);
            assertEquals(SyncChunkCodec.chunkCount(size, 256 * 1024), chunks.size(),
                    "size " + size);
        }
    }

    @Test
    void chunkChecksumDetectsDifferentContent() {
        byte[] first = {1, 2, 3};
        byte[] second = {1, 2, 4};
        assertEquals(SyncChunkCodec.checksum(first), SyncChunkCodec.checksum(new byte[]{1, 2, 3}));
        assertTrue(!SyncChunkCodec.checksum(first).equals(SyncChunkCodec.checksum(second)));
    }

    // ─── 包物化 ───

    @Test
    void materializeIsContentAddressedAndIdempotent(@TempDir Path tempDir) {
        SyncPackageService service = new SyncPackageService(properties(tempDir.toString()),
                new ObjectMapper());
        byte[] payload = "{\"changeSets\":[]}".getBytes();

        SyncPackageService.MaterializedPackage first = service.materialize(payload);
        SyncPackageService.MaterializedPackage second = service.materialize(payload);

        assertEquals(first.packageHash(), second.packageHash(),
                "同一内容必须落在同一个文件上，否则连点五次会产生五份副本");
        assertEquals(first.file(), second.file());
        assertEquals(payload.length, first.sizeBytes());
        assertTrue(Files.isRegularFile(first.file()));
    }

    @Test
    void materializeRejectsOversizedPackageBeforeWriting(@TempDir Path tempDir) {
        SyncTransportProperties properties = properties(tempDir.toString());
        properties.setMaxPackageBytes(1024);
        SyncPackageService service = new SyncPackageService(properties, new ObjectMapper());
        try {
            service.materialize(new byte[2048]);
            throw new AssertionError("expected oversized package to be rejected");
        } catch (IllegalArgumentException expected) {
            assertTrue(expected.getMessage().contains("上限"));
        }
        // 拒绝时必须没有留下半成品。
        try (var entries = Files.list(tempDir)) {
            assertEquals(0, entries.count(), "超限包不得产出任何文件");
        } catch (Exception e) {
            throw new AssertionError(e);
        }
    }

    @Test
    void findRejectsNonHashPackageIds(@TempDir Path tempDir) {
        SyncPackageService service = new SyncPackageService(properties(tempDir.toString()),
                new ObjectMapper());
        assertNull(service.find("../../etc/passwd"));
        assertNull(service.find("not-a-hash"));
        assertNull(service.find(null));
    }

    @Test
    void serializeProducesStableBytesForSamePayload() {
        SyncPackageService service = new SyncPackageService(properties("ignored"),
                new ObjectMapper());
        SyncBatchPackage payload = new SyncBatchPackage("1", 1, 42L,
                List.of(), List.of(), false, false);
        byte[] first = service.serialize(payload);
        byte[] second = service.serialize(payload);
        assertArrayEquals(first, second);
        assertNotNull(SyncPackageService.sha256(first));
    }

    @Test
    void packageTtlIsNeverShorterThanTicketTtl() {
        SyncTransportProperties properties = properties("ignored");
        properties.setDownloadTicketTtl(java.time.Duration.ofMinutes(10));
        properties.setPackageTtl(java.time.Duration.ofMinutes(1));
        assertEquals(java.time.Duration.ofMinutes(10), properties.effectivePackageTtl(),
                "包先于票据过期，会让续传中途发现文件已被清理");
    }

    @Test
    void purgesExpiredPackagesOnly(@TempDir Path tempDir) throws Exception {
        SyncPackageService service = new SyncPackageService(properties(tempDir.toString()),
                new ObjectMapper());
        SyncPackageService.MaterializedPackage fresh = service.materialize("fresh".getBytes());
        SyncPackageService.MaterializedPackage stale = service.materialize("stale".getBytes());
        Files.setLastModifiedTime(stale.file(),
                java.nio.file.attribute.FileTime.fromMillis(System.currentTimeMillis() - 3_600_000));

        service.purgeExpired();

        assertTrue(Files.isRegularFile(fresh.file()), "未过期的包不能被清理");
        assertTrue(!Files.exists(stale.file()), "过期的包必须被清理");
    }

    // ─── B1 供给投影 ───

    @Test
    void projectionKeepsB1FieldNamesAndCursor() {
        AgentSyncFeed.FileEntry entry = new AgentSyncFeed.FileEntry("c1", 7L, "src/app.js",
                "modify", "pending", true, true, false, false, "A", "B", "2026-11-24T10:00:00");
        AgentSyncFeed feed = new AgentSyncFeed(
                List.of(new AgentSyncFeed.ChangeSet(7L, 3L, "pending", "2026-11-24T10:00:00",
                        List.of(entry))),
                List.of(entry),
                new AgentSyncFeed.Cursor(7L, "2026-11-24T10:00:01", "c1"),
                false, false, false);

        SyncBatchPackage payload = SyncBatchPackage.of("42", 42, feed);

        assertEquals("42", payload.workspaceId());
        assertEquals(42, payload.projectId());
        assertEquals(7L, payload.afterChangeSetId());
        assertEquals(2, payload.fileCount(), "集合内文件与尾巴文件都要计入进度分母");
        SyncBatchPackage.FileEntry projected = payload.changeSets().get(0).files().get(0);
        assertEquals("src/app.js", projected.relativePath());
        assertEquals(true, projected.beforeExisted());
    }

    /**
     * 内容寻址必须对"同一份内容"稳定。{@code tailUpdateTime} 每次请求都在变
     * （= 请求时刻 − 重叠窗口），一旦被写进包体，同一份内容每次都会产出不同字节，
     * 内容寻址就完全失效。
     *
     * <p>这不是理论问题：S3 实机验证时连点六次，产出了六个 8.89 MB 的包，
     * 逐字节比对只差 3 个字符——全是那个时间戳。
     */
    @Test
    void packageBytesIgnoreVolatileCursorTime(@TempDir Path tempDir) {
        SyncPackageService service = new SyncPackageService(properties(tempDir.toString()),
                new ObjectMapper());
        AgentSyncFeed.FileEntry entry = new AgentSyncFeed.FileEntry("c1", 7L, "src/app.js",
                "modify", "pending", true, true, false, false, "A", "B", "2026-11-24T10:00:00");

        SyncBatchPackage first = SyncBatchPackage.of("42", 42, feedWithTail(entry, "2026-11-24T10:00:01"));
        SyncBatchPackage second = SyncBatchPackage.of("42", 42, feedWithTail(entry, "2026-11-24T10:05:37"));

        byte[] firstBytes = service.serialize(first);
        byte[] secondBytes = service.serialize(second);
        assertArrayEquals(firstBytes, secondBytes,
                "两次请求的内容必须字节相同，否则内容寻址无法复用已物化的包");

        assertEquals(service.materialize(firstBytes).packageHash(),
                service.materialize(secondBytes).packageHash());
    }

    /** 同一份内容重复物化只能产生一个文件。 */
    @Test
    void repeatedMaterializeOfSameContentSharesOneFile(@TempDir Path tempDir) {
        SyncPackageService service = new SyncPackageService(properties(tempDir.toString()),
                new ObjectMapper());
        AgentSyncFeed.FileEntry entry = new AgentSyncFeed.FileEntry("c1", 7L, "src/app.js",
                "modify", "pending", true, true, false, false, "A", "B", "2026-11-24T10:00:00");
        SyncBatchPackage payload = SyncBatchPackage.of("42", 42, feedWithTail(entry, "2026-11-24T10:00:01"));
        byte[] bytes = service.serialize(payload);

        for (int attempt = 0; attempt < 5; attempt++) {
            service.materialize(bytes);
        }
        try (var entries = Files.list(tempDir)) {
            assertEquals(1, entries.count(), "连点五次应当只有一个物化产物");
        } catch (Exception e) {
            throw new AssertionError(e);
        }
    }

    private AgentSyncFeed feedWithTail(AgentSyncFeed.FileEntry entry, String tailUpdateTime) {
        return new AgentSyncFeed(
                List.of(new AgentSyncFeed.ChangeSet(7L, 3L, "pending", "2026-11-24T10:00:00",
                        List.of(entry))),
                List.of(entry),
                new AgentSyncFeed.Cursor(7L, tailUpdateTime, "c1"),
                false, false, false);
    }
}
