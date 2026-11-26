package com.labex.labexagent.sync;

import static org.junit.jupiter.api.Assertions.assertEquals;

import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.util.HexFormat;
import java.util.List;
import org.junit.jupiter.api.Test;

/**
 * 双端共享的传输分片向量（{@code shared/sync-transport-vectors.json}）。
 *
 * <p><b>为什么必须有它</b>：分片算术、base64 膨胀、CRC32 校验和这三件事
 * 在 Java 与 Go 里各实现一次。只要有一侧的片长算法、填充处理或校验多项式
 * 与另一侧不同，线上表现就是"每次下载都哈希不符"——而这在单元测试里看不见，
 * 因为两侧各自的测试都用自己产出的分片做输入。
 *
 * <p>向量由<b>服务端实现</b>生成（服务端决定切法），Go 侧断言能复现同样的
 * 片数、片长与校验和。这与 S1 的判定向量同一套思路：一个权威生成器 + 两端读取。
 *
 * <p>本类在每次 {@code mvn test} 时都会重新生成并比对，所以文件一旦与实现
 * 不一致就立即失败；带 {@code -Dlabex.sync.writeTransportVectors=true}
 * 才会回写文件（用于实现有意的算法变更）。
 */
class SyncTransportVectorsTest {

    /** 固定 256 KiB 帧上限：协议常量，不随配置变化。 */
    private static final long FRAME_LIMIT = 256 * 1024;

    private record Case(String name, int payloadBytes) {
    }

    private static final List<Case> CASES = List.of(
            new Case("empty", 0),
            new Case("single-byte", 1),
            new Case("one-byte-short-of-chunk", 195_839),
            new Case("exactly-one-chunk", 195_840),
            new Case("one-byte-over-chunk", 195_841),
            new Case("half-mib", 512 * 1024),
            new Case("one-mib", 1024 * 1024),
            new Case("exactly-http-threshold", 4 * 1024 * 1024));

    @Test
    void sharedTransportVectorsMatchImplementation() throws IOException {
        String generated = generate();
        Path file = locateVectorsFile();
        if (Boolean.getBoolean("labex.sync.writeTransportVectors")) {
            Files.createDirectories(file.getParent());
            Files.writeString(file, generated, StandardCharsets.UTF_8);
            return;
        }
        String existing = Files.readString(file, StandardCharsets.UTF_8);
        assertEquals(existing.replace("\r\n", "\n"), generated.replace("\r\n", "\n"),
                "shared/sync-transport-vectors.json 与 Java 实现不一致。"
                        + "确认这是有意的算法变更后，用 -Dlabex.sync.writeTransportVectors=true 重新生成，"
                        + "再跑 Go 侧的 TestSharedTransportVectors。");
    }

    /** 生成向量文本。格式固定，便于 Go 侧解析与 diff。 */
    private String generate() {
        StringBuilder builder = new StringBuilder();
        builder.append("{\n");
        builder.append("  \"$comment\": \"双端共享的传输分片向量。由 SyncTransportVectorsTest 从服务端实现生成，Go 侧 TestSharedTransportVectors 断言能复现同样的片数、片长与校验和。改这里必须两端同时跑通。\",\n");
        builder.append("  \"version\": 1,\n");
        builder.append("  \"frameLimitBytes\": ").append(FRAME_LIMIT).append(",\n");
        builder.append("  \"chunkPayloadBytes\": ").append(SyncChunkCodec.chunkPayloadBytes(FRAME_LIMIT))
                .append(",\n");
        builder.append("  \"checksumAlgorithm\": \"crc32-ieee\",\n");
        builder.append("  \"vectors\": [\n");
        for (int index = 0; index < CASES.size(); index++) {
            Case testCase = CASES.get(index);
            byte[] payload = payloadOf(testCase.payloadBytes());
            List<SyncChunk> chunks = SyncChunkCodec.split("ws", "batch", payload, FRAME_LIMIT);
            builder.append("    {\n");
            builder.append("      \"name\": \"").append(testCase.name()).append("\",\n");
            builder.append("      \"payloadBytes\": ").append(testCase.payloadBytes()).append(",\n");
            builder.append("      \"payloadSha256\": \"").append(sha256(payload)).append("\",\n");
            builder.append("      \"total\": ").append(chunks.size()).append(",\n");
            builder.append("      \"chunks\": [");
            for (int chunkIndex = 0; chunkIndex < chunks.size(); chunkIndex++) {
                SyncChunk chunk = chunks.get(chunkIndex);
                int decodedBytes = java.util.Base64.getDecoder().decode(chunk.data()).length;
                builder.append(chunkIndex == 0 ? "\n" : ",\n");
                builder.append("        { \"seq\": ").append(chunk.seq())
                        .append(", \"decodedBytes\": ").append(decodedBytes)
                        .append(", \"checksum\": \"").append(chunk.checksum()).append("\" }");
            }
            builder.append(chunks.isEmpty() ? "]\n" : "\n      ]\n");
            builder.append("    }").append(index == CASES.size() - 1 ? "\n" : ",\n");
        }
        builder.append("  ]\n");
        builder.append("}\n");
        return builder.toString();
    }

    /**
     * 固定伪随机载荷。两端必须用同一条生成规则，否则同一向量在两侧的
     * 输入不同，比比对的就不是"实现是否一致"而是"载荷是否一致"。
     */
    static byte[] payloadOf(int size) {
        byte[] payload = new byte[size];
        for (int i = 0; i < size; i++) {
            payload[i] = (byte) (((long) i * 131 + 17) % 256);
        }
        return payload;
    }

    private static String sha256(byte[] payload) {
        try {
            return HexFormat.of().formatHex(MessageDigest.getInstance("SHA-256").digest(payload));
        } catch (NoSuchAlgorithmException e) {
            throw new IllegalStateException(e);
        }
    }

    /** 从当前目录向上找仓库根的 {@code shared/sync-transport-vectors.json}。 */
    static Path locateVectorsFile() {
        Path directory = Path.of("").toAbsolutePath();
        for (int depth = 0; depth < 6 && directory != null; depth++) {
            Path candidate = directory.resolve("shared").resolve("sync-transport-vectors.json");
            if (Files.exists(candidate)) {
                return candidate;
            }
            directory = directory.getParent();
        }
        // 文件尚不存在时按"当前目录视为 backend/"定位到仓库根。
        return Path.of("").toAbsolutePath().resolve("..").normalize()
                .resolve("shared").resolve("sync-transport-vectors.json");
    }
}
