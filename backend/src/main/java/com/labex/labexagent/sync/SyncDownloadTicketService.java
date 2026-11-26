package com.labex.labexagent.sync;

import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.security.SecureRandom;
import java.time.Instant;
import java.util.Base64;
import java.util.HexFormat;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import javax.crypto.Mac;
import javax.crypto.spec.SecretKeySpec;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.scheduling.annotation.Scheduled;
import org.springframework.stereotype.Service;

/**
 * 签发与校验 HTTP 数据面的下载票据（design §3.3、FR-T-02b）。
 *
 * <p>大载荷不走 WSS 而走独立 HTTP，是因为 {@code Range} 是 HTTP 原生能力：
 * 断点续传不必自己实现。代价是每次 GET 都是一次新的鉴权，所以需要一个
 * <b>短期、绑定设备、绑定包</b>的票据，而不是让 daemon 在 URL 里带账号 JWT。
 *
 * <h2>与 design §3.3 的一处必要偏离</h2>
 *
 * <p>原文写「一次性使用，用后即失效」。这与同一条目里的「按 {@code Range} 续传」
 * 直接冲突：续传本身就是对同一个 URL 的第二次请求。两者只能取一个。
 *
 * <p>取「有效期内可多次读取」，因为票据真正要防的是「URL 被别的设备拿走」和
 * 「URL 长期有效」，这两点由 <b>设备绑定 + 10 分钟有效期 + 包哈希绑定</b> 保证；
 * 而同设备重复读取同一份内容不产生任何额外授权。反过来，一次性票据会让
 * AC-T-02b（中断后按 Range 续传）无法通过——每次续传都要重新申请票据，
 * 断网期间恰好申请不到。
 *
 * <p>票据存内存而不落库：当前是单实例部署（见 AGENTS.md 部署拓扑），
 * 重启后票据丢失的后果是 daemon 收到 401 并重新申请——这条路径本来就必须实现
 * （票据过期走同一条路），所以不构成新的失败模式。等到多实例或需要审计时再落库，
 * 届时新增 {@code t_agent_device_download_ticket} 与 {@code t_agent_device} 一起做
 * （后者属于 S4）。
 */
@Service
public class SyncDownloadTicketService {

    private static final Logger log = LoggerFactory.getLogger(SyncDownloadTicketService.class);
    private static final String PURPOSE = "sync-download-ticket:";
    private static final SecureRandom RANDOM = new SecureRandom();

    /** 一张票据的全部授权事实。签名覆盖其中每一个字段。 */
    public record Ticket(String ticketId, String deviceId, int projectId, String packageHash,
                         long sizeBytes, Instant expiresAt) {
    }

    /** 票据校验结果。失败原因分开，是因为后续动作不同。 */
    public enum Verdict {
        /** 通过。 */
        OK,
        /** 结构不完整或字段非法。 */
        MALFORMED,
        /** 签名不匹配。 */
        SIGNATURE_MISMATCH,
        /** 已过期。 */
        EXPIRED,
        /** 设备与票据不符（换了设备用同一个 URL）。 */
        DEVICE_MISMATCH
    }

    private final SyncTransportProperties properties;
    private final SecretKeySpec signingKey;
    private final Map<String, Ticket> tickets = new ConcurrentHashMap<>();

    public SyncDownloadTicketService(SyncTransportProperties properties,
                                     @Value("${jwt.secret}") String secret) {
        this.properties = properties;
        // 用途前缀让两种令牌不能互相冒用：拿账号 JWT 当票据签名，
        // 或拿票据签名去伪造 JWT，都会因为 HMAC 输入不同而失败。
        this.signingKey = new SecretKeySpec(
                sha256((PURPOSE + secret).getBytes(StandardCharsets.UTF_8)), "HmacSHA256");
    }

    /**
     * 为一个已物化的包签发票据。
     *
     * @param baseUrl 对外可访问的根地址（不含 /api），例如 {@code https://host}；
     *                daemon 直接 GET 这个地址，不经过前端代理
     */
    public IssuedTicket issue(String deviceId, int projectId, SyncPackageService.MaterializedPackage pkg,
                              String baseUrl) {
        if (deviceId == null || deviceId.isBlank()) {
            throw new IllegalArgumentException("deviceId is required to issue a download ticket");
        }
        byte[] nonce = new byte[16];
        RANDOM.nextBytes(nonce);
        String ticketId = HexFormat.of().formatHex(nonce);
        Instant expiresAt = Instant.now().plus(properties.getDownloadTicketTtl());
        Ticket ticket = new Ticket(ticketId, deviceId, projectId, pkg.packageHash(),
                pkg.sizeBytes(), expiresAt);
        tickets.put(ticketId, ticket);
        String url = trimTrailingSlash(baseUrl) + "/api/sync/download/" + ticketId
                + "?sig=" + sign(ticket);
        return new IssuedTicket(ticketId, url, expiresAt.toString(), pkg.packageHash(), pkg.sizeBytes());
    }

    /**
     * 校验一张票据。
     *
     * <p>顺序是刻意的：先验签，再比设备，最后看有效期。
     * 反过来的话，一个签名错的过期票据会得到「已过期」，等于向攻击者确认
     * 这个 ticket_id 曾经存在。
     */
    public Verdict verify(String ticketId, String signature, String deviceId) {
        if (ticketId == null || ticketId.isBlank() || signature == null || signature.isBlank()) {
            return Verdict.MALFORMED;
        }
        Ticket ticket = tickets.get(ticketId);
        if (ticket == null) {
            // 过期清理后自然消失，与"从未签发"无法区分——这正是我们想要的：
            // 不给探测者"这个 id 存在过"的信号。
            return Verdict.MALFORMED;
        }
        if (!MessageDigest.isEqual(sign(ticket).getBytes(StandardCharsets.UTF_8),
                signature.getBytes(StandardCharsets.UTF_8))) {
            return Verdict.SIGNATURE_MISMATCH;
        }
        if (deviceId == null || !deviceId.equals(ticket.deviceId())) {
            return Verdict.DEVICE_MISMATCH;
        }
        if (Instant.now().isAfter(ticket.expiresAt())) {
            return Verdict.EXPIRED;
        }
        return Verdict.OK;
    }

    /** 取票据承载的事实。只在 {@link #verify} 返回 OK 之后调用。 */
    public Ticket requireTicket(String ticketId) {
        Ticket ticket = tickets.get(ticketId);
        if (ticket == null) {
            throw new IllegalStateException("ticket disappeared after verification");
        }
        return ticket;
    }

    /**
     * 清理过期票据。
     *
     * <p>不清理会让 map 随同步次数单调增长：每次同步签一张，一天几百张，
     * 而票据在 10 分钟后再也没有任何用途。
     */
    @Scheduled(fixedDelayString = "${labex-agent.sync.transport.ticket-cleanup-interval-ms:60000}")
    public void purgeExpired() {
        Instant now = Instant.now();
        int before = tickets.size();
        tickets.entrySet().removeIf(entry -> now.isAfter(entry.getValue().expiresAt()));
        int removed = before - tickets.size();
        if (removed > 0) {
            log.debug("SYNC_TICKETS_PURGED count={} remaining={}", removed, tickets.size());
        }
    }

    /** 在线票据数，供监控与测试。 */
    public int liveTicketCount() {
        return tickets.size();
    }

    private String sign(Ticket ticket) {
        try {
            Mac mac = Mac.getInstance("HmacSHA256");
            mac.init(signingKey);
            String payload = ticket.ticketId() + "\n" + ticket.deviceId() + "\n"
                    + ticket.projectId() + "\n" + ticket.packageHash() + "\n"
                    + ticket.sizeBytes() + "\n" + ticket.expiresAt().getEpochSecond();
            return Base64.getUrlEncoder().withoutPadding()
                    .encodeToString(mac.doFinal(payload.getBytes(StandardCharsets.UTF_8)));
        } catch (Exception e) {
            throw new IllegalStateException("download ticket signing is unavailable", e);
        }
    }

    private static byte[] sha256(byte[] input) {
        try {
            return MessageDigest.getInstance("SHA-256").digest(input);
        } catch (Exception e) {
            throw new IllegalStateException("SHA-256 is unavailable", e);
        }
    }

    private static String trimTrailingSlash(String value) {
        if (value == null) {
            return "";
        }
        String trimmed = value.trim();
        while (trimmed.endsWith("/")) {
            trimmed = trimmed.substring(0, trimmed.length() - 1);
        }
        return trimmed;
    }

    /** 签发结果，直接作为 REST 响应体。 */
    public record IssuedTicket(String ticketId, String url, String expiresAt,
                               String packageHash, long sizeBytes) {
    }
}
