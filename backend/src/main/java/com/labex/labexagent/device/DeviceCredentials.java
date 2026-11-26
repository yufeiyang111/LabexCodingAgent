package com.labex.labexagent.device;

import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.security.SecureRandom;
import java.util.Base64;
import java.util.HexFormat;

/**
 * 设备凭据的生成与摘要。
 *
 * <p>两种凭据都走同一条规则：**明文只出现一次，库里只留摘要**。
 * refresh token 在 {@code /devices/register} 的响应体里出现一次，之后任何查询都拿不回来；
 * session ticket 只在 {@code auth.hello_ack} 里出现一次，只存在 daemon 内存里。
 *
 * <p>用 SHA-256 而不是 BCrypt：凭据本身是 32 字节随机数，不是人选的密码，
 * 不存在字典攻击空间；而握手路径上每次都要验一次，BCrypt 的慢速在这里只会
 * 变成每秒能处理多少个握手的问题。人选的密码（{@code t_user.password_hash}）
 * 仍用 BCrypt，两者不是同一类东西。
 */
public final class DeviceCredentials {

    private static final SecureRandom RANDOM = new SecureRandom();

    /** refresh token 的字节数。32 字节 = 256 位，暴力不可行。 */
    private static final int TOKEN_BYTES = 32;

    private DeviceCredentials() {
    }

    /** 生成一个新的 refresh token（URL 安全 base64，无填充）。 */
    public static String newRefreshToken() {
        return randomToken();
    }

    /** 生成一个新的 session ticket。 */
    public static String newSessionTicket() {
        return randomToken();
    }

    /**
     * 生成配对码：8 位，去掉易混字符（0/O、1/I/L）。
     *
     * <p>32 个字符 ^ 8 ≈ 1.1 万亿组合，配合 5 分钟与单次使用，
     * 暴力尝试在时间上不可行。
     */
    public static String newPairCode() {
        final String alphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789";
        StringBuilder builder = new StringBuilder(8);
        for (int index = 0; index < 8; index++) {
            builder.append(alphabet.charAt(RANDOM.nextInt(alphabet.length())));
        }
        return builder.toString();
    }

    /** 凭据摘要：SHA-256 的十六进制（64 字符）。 */
    public static String digest(String credential) {
        try {
            byte[] hash = MessageDigest.getInstance("SHA-256")
                    .digest(credential.getBytes(StandardCharsets.UTF_8));
            return HexFormat.of().formatHex(hash);
        } catch (NoSuchAlgorithmException e) {
            throw new IllegalStateException("SHA-256 is unavailable", e);
        }
    }

    /**
     * 常量时间比较两个摘要。
     *
     * <p>用 {@link MessageDigest#isEqual} 而不是 {@code equals}：后者一旦发现不同就返回，
     * 比较耗时会泄露"前几个字符猜对了"。配对码是唯一可被在线枚举的凭据，这条必须守住。
     */
    public static boolean matches(String expectedDigest, String candidateDigest) {
        if (expectedDigest == null || candidateDigest == null) {
            return false;
        }
        return MessageDigest.isEqual(expectedDigest.getBytes(StandardCharsets.UTF_8),
                candidateDigest.getBytes(StandardCharsets.UTF_8));
    }

    private static String randomToken() {
        byte[] buffer = new byte[TOKEN_BYTES];
        RANDOM.nextBytes(buffer);
        return Base64.getUrlEncoder().withoutPadding().encodeToString(buffer);
    }
}
