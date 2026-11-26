package com.labex.labexagent.sync;

import com.fasterxml.jackson.databind.ObjectMapper;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardCopyOption;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.time.Duration;
import java.time.Instant;
import java.util.HexFormat;
import java.util.stream.Stream;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.scheduling.annotation.Scheduled;
import org.springframework.stereotype.Service;

/**
 * 把一次同步下发物化成"可分发的一段字节"：序列化、落盘、算哈希、定期清理。
 *
 * <p>物化的唯一理由是 HTTP 通道：{@code Range} 需要服务端能对同一个对象
 * 反复读取任意区间，不能每次请求都重新查库、重新拼 JSON。WSS 通道不经过本类。
 *
 * <p><b>为什么文件名是哈希</b>：同一个 {@code (projectId, afterCursor, 内容)} 反复触发同步
 * 会产出完全相同的字节。按内容寻址让它们落在同一个文件上，不需要"先查有没有再决定写不写"，
 * 也不会因为用户连点五次而产生五份 44 MB 的副本。
 */
@Service
public class SyncPackageService {

    private static final Logger log = LoggerFactory.getLogger(SyncPackageService.class);

    /** 一个已物化的包。{@code file} 在清理前一直可读。 */
    public record MaterializedPackage(String packageId, String packageHash, long sizeBytes, Path file) {
    }

    private final SyncTransportProperties properties;
    private final ObjectMapper objectMapper;

    public SyncPackageService(SyncTransportProperties properties, ObjectMapper objectMapper) {
        this.properties = properties;
        this.objectMapper = objectMapper;
    }

    /**
     * 序列化。返回的字节同时是三条通道承载的内容，也是通道选择的计量对象——
     * 用同一个字节数组计量与发送，避免"按 A 选通道、发 B"。
     */
    public byte[] serialize(SyncBatchPackage payload) {
        try {
            return objectMapper.writeValueAsBytes(payload);
        } catch (IOException e) {
            throw new UncheckedIOException("serialize sync package", e);
        }
    }

    /**
     * 把字节物化到受控目录，返回路径与哈希。
     *
     * <p>先写临时文件再原子改名：并发的两次同步可能同时物化同一份内容，
     * 直接写目标路径会让其中一个读者读到写了一半的文件——而这个文件正是
     * 拿来喂 {@code Range} 的，半份内容会被当成完整包校验失败。
     */
    public MaterializedPackage materialize(byte[] payload) {
        if (payload.length > properties.getMaxPackageBytes()) {
            throw new IllegalArgumentException("同步包超过大小上限 "
                    + (properties.getMaxPackageBytes() / 1024 / 1024) + "MB，请缩小单批文件数");
        }
        String hash = sha256(payload);
        Path directory = Path.of(properties.getPackageStorageDir()).toAbsolutePath().normalize();
        Path target = directory.resolve(hash + ".json");
        try {
            Files.createDirectories(directory);
            if (!Files.isRegularFile(target)) {
                Path temp = Files.createTempFile(directory, ".sync-pkg-", ".tmp");
                try {
                    Files.write(temp, payload);
                    Files.move(temp, target, StandardCopyOption.ATOMIC_MOVE,
                            StandardCopyOption.REPLACE_EXISTING);
                } finally {
                    Files.deleteIfExists(temp);
                }
            }
        } catch (IOException e) {
            throw new UncheckedIOException("materialize sync package", e);
        }
        return new MaterializedPackage(hash, hash, payload.length, target);
    }

    /** 按 id 取回已物化的包；不存在时返回 null（可能是过期清理，也可能是伪造）。 */
    public MaterializedPackage find(String packageId) {
        if (packageId == null || !packageId.matches("[0-9a-f]{64}")) {
            return null;
        }
        Path target = Path.of(properties.getPackageStorageDir()).toAbsolutePath().normalize()
                .resolve(packageId + ".json");
        if (!Files.isRegularFile(target)) {
            return null;
        }
        try {
            return new MaterializedPackage(packageId, packageId, Files.size(target), target);
        } catch (IOException e) {
            log.warn("SYNC_PACKAGE_STAT_FAILED packageId={} reason={}", packageId, e.getMessage());
            return null;
        }
    }

    /**
     * 清理过期包。
     *
     * <p>用文件 mtime 而不是台账：本类没有持久化索引，进程重启后台账会先于文件丢失，
     * 而 mtime 是文件自己的属性，重启不影响它。保留时长按
     * {@link SyncTransportProperties#effectivePackageTtl()}——必须长于票据有效期，
     * 否则持票的 daemon 会在续传中途发现文件已被清理。
     */
    @Scheduled(fixedDelayString = "${labex-agent.sync.transport.cleanup-interval-ms:600000}")
    public void purgeExpired() {
        Path directory = Path.of(properties.getPackageStorageDir()).toAbsolutePath().normalize();
        if (!Files.isDirectory(directory)) {
            return;
        }
        Duration ttl = properties.effectivePackageTtl();
        Instant cutoff = Instant.now().minus(ttl);
        int removed = 0;
        try (Stream<Path> entries = Files.list(directory)) {
            for (Path entry : entries.toList()) {
                String name = entry.getFileName().toString();
                if (!name.endsWith(".json") && !name.endsWith(".tmp")) {
                    continue;
                }
                try {
                    if (Files.getLastModifiedTime(entry).toInstant().isBefore(cutoff)) {
                        Files.deleteIfExists(entry);
                        removed++;
                    }
                } catch (IOException e) {
                    log.debug("SYNC_PACKAGE_PURGE_SKIPPED path={} reason={}", entry, e.getMessage());
                }
            }
        } catch (IOException e) {
            log.warn("SYNC_PACKAGE_PURGE_FAILED reason={}", e.getMessage());
            return;
        }
        if (removed > 0) {
            log.info("SYNC_PACKAGE_PURGED count={} ttl={}", removed, ttl);
        }
    }

    /**
     * 计算包哈希。
     *
     * <p>它改变下一步做什么：daemon 拿到 206 分片后必须把整包拼完再比对这个值，
     * 不符就整包丢弃重下（design §3.3）。没有它，残缺下载会被直接写进工作目录。
     */
    static String sha256(byte[] payload) {
        try {
            return HexFormat.of().formatHex(MessageDigest.getInstance("SHA-256").digest(payload));
        } catch (NoSuchAlgorithmException e) {
            throw new IllegalStateException("SHA-256 is unavailable", e);
        }
    }
}
