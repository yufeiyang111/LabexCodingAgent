package com.labex.labexagent.sync;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.nio.charset.StandardCharsets;
import org.junit.jupiter.api.Test;

/** Range 解析与 Content-Range 生成。 */
class SyncDownloadRangeTest {

    private final SyncDownloadControllerSupport support = new SyncDownloadControllerSupport();

    @Test
    void noRangeHeaderMeansWholeFile() {
        SyncDownloadControllerSupport.RangeParse parsed = support.parseRange(null, 1000);
        assertNull(parsed.range());
        assertNull(parsed.error());

        parsed = support.parseRange("   ", 1000);
        assertNull(parsed.range());
        assertNull(parsed.error());
    }

    @Test
    void openEndedRangeRunsToEndOfFile() {
        SyncDownloadControllerSupport.RangeParse parsed = support.parseRange("bytes=1024-", 4096);
        assertNull(parsed.error());
        assertNotNull(parsed.range());
        assertEquals(1024, parsed.range().start());
        assertEquals(-1, parsed.range().endInclusive());
        assertEquals(3072, parsed.range().length(4096));
    }

    @Test
    void closedRangeIsHonoured() {
        SyncDownloadControllerSupport.RangeParse parsed = support.parseRange("bytes=100-199", 4096);
        assertNull(parsed.error());
        assertEquals(100, parsed.range().length(4096));
    }

    /** 结束位置超过文件末尾时按"到末尾"处理，这是规范行为而不是错误。 */
    @Test
    void endBeyondFileIsClamped() {
        SyncDownloadControllerSupport.RangeParse parsed = support.parseRange("bytes=4000-9999", 4096);
        assertNull(parsed.error());
        assertEquals(96, parsed.range().length(4096));
    }

    /** 416 的判据是"起点超过文件长度"，daemon 据此丢弃已下载内容从 0 重来。 */
    @Test
    void startBeyondFileIsReportedAsRangeError() {
        SyncDownloadControllerSupport.RangeParse parsed = support.parseRange("bytes=4096-", 4096);
        assertEquals("range-start-beyond-file", parsed.error());
        assertNull(parsed.range());
    }

    /**
     * 多区间明确拒绝而不是"取第一段"：返回 multipart/byteranges 需要客户端按边界
     * 重新拼装，而 daemon 的续传永远只要一段。接受它等于多一条从未被验证的路径。
     */
    @Test
    void multiRangeIsRejected() {
        SyncDownloadControllerSupport.RangeParse parsed = support.parseRange("bytes=0-99,200-299", 4096);
        assertNotNull(parsed.error());
        assertNull(parsed.range());
    }

    @Test
    void malformedRangesAreRejected() {
        for (String header : new String[]{
                "bytes", "bytes=", "bytes=-", "bytes=abc-", "bytes=0-abc",
                "items=0-10", "bytes=200-100"}) {
            SyncDownloadControllerSupport.RangeParse parsed = support.parseRange(header, 4096);
            assertNotNull(parsed.error(), "应拒绝 " + header);
        }
    }

    @Test
    void contentRangeHeaderShapes() {
        assertEquals("bytes 1024-4095/4096",
                support.contentRangeHeader(new SyncDownloadControllerSupport.ByteRange(1024, -1), 4096));
        assertEquals("bytes 0-1023/4096",
                support.contentRangeHeader(new SyncDownloadControllerSupport.ByteRange(0, 1023), 4096));
        // 结束位置越界时按文件末尾输出，不能回一个超出文件长度的 Content-Range。
        assertEquals("bytes 4000-4095/4096",
                support.contentRangeHeader(new SyncDownloadControllerSupport.ByteRange(4000, 9999), 4096));
    }

    @Test
    void writeRangeEmitsExactlyTheRequestedSlice(@org.junit.jupiter.api.io.TempDir
                                                 java.nio.file.Path tempDir) throws Exception {
        byte[] payload = new byte[10_000];
        for (int i = 0; i < payload.length; i++) {
            payload[i] = (byte) (i % 251);
        }
        java.nio.file.Path file = tempDir.resolve("pkg.json");
        java.nio.file.Files.write(file, payload);

        var buffer = new java.io.ByteArrayOutputStream();
        support.writeRange(file, new SyncDownloadControllerSupport.ByteRange(2500, 3499),
                payload.length, buffer);

        byte[] slice = java.util.Arrays.copyOfRange(payload, 2500, 3500);
        assertArrayEquals(slice, buffer.toByteArray());
    }

    @Test
    void writeRangeToEndOfFile(@org.junit.jupiter.api.io.TempDir java.nio.file.Path tempDir)
            throws Exception {
        byte[] payload = "0123456789".getBytes(StandardCharsets.UTF_8);
        java.nio.file.Path file = tempDir.resolve("pkg.json");
        java.nio.file.Files.write(file, payload);

        var buffer = new java.io.ByteArrayOutputStream();
        support.writeRange(file, new SyncDownloadControllerSupport.ByteRange(7, -1),
                payload.length, buffer);

        assertEquals("789", buffer.toString(StandardCharsets.UTF_8));
    }

    @Test
    void sizeOfReturnsMinusOneForMissingFile(@org.junit.jupiter.api.io.TempDir
                                             java.nio.file.Path tempDir) {
        assertEquals(-1, support.sizeOf(tempDir.resolve("absent.json")));
        assertTrue(support.sizeOf(tempDir) == -1, "目录不能当成包");
    }
}
