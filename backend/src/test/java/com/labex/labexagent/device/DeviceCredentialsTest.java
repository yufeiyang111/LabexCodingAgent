package com.labex.labexagent.device;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotEquals;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import org.junit.jupiter.api.Test;

/** 凭据生成与摘要：不可预测、不可逆、常量时间比较。 */
class DeviceCredentialsTest {

    @Test
    void tokensAreUnpredictableAndDistinct() {
        String first = DeviceCredentials.newRefreshToken();
        String second = DeviceCredentials.newRefreshToken();
        assertNotEquals(first, second);
        // 32 字节 base64url 无填充 = 43 字符。
        assertEquals(43, first.length());
        assertTrue(first.matches("[A-Za-z0-9_-]+"), "token must be URL-safe: " + first);
    }

    @Test
    void sessionTicketsAreAlsoDistinct() {
        assertNotEquals(DeviceCredentials.newSessionTicket(), DeviceCredentials.newSessionTicket());
    }

    /**
     * 配对码：8 位、无易混字符。
     *
     * 去掉 0/O/1/I/L 不是为了好看——用户从网页抄到另一台机器时，
     * 混淆字符会导致"码明明是对的却提示无效"。
     */
    @Test
    void pairCodeUsesUnambiguousAlphabet() {
        for (int index = 0; index < 200; index++) {
            String code = DeviceCredentials.newPairCode();
            assertEquals(8, code.length());
            assertFalse(code.contains("0") || code.contains("O")
                    || code.contains("1") || code.contains("I") || code.contains("L"),
                    "ambiguous character in " + code);
            assertTrue(code.matches("[A-Z2-9]+"), "unexpected alphabet: " + code);
        }
    }

    @Test
    void pairCodesAreDistinct() {
        java.util.Set<String> seen = new java.util.HashSet<>();
        for (int index = 0; index < 500; index++) {
            seen.add(DeviceCredentials.newPairCode());
        }
        // 32^8 ≈ 1.1e12，500 次抽样几乎不可能碰撞；出现重复说明随机源有问题。
        assertEquals(500, seen.size());
    }

    @Test
    void digestIsStableAndHex() {
        String digest = DeviceCredentials.digest("ABCD1234");
        assertEquals(64, digest.length());
        assertTrue(digest.matches("[0-9a-f]{64}"));
        assertEquals(digest, DeviceCredentials.digest("ABCD1234"));
        assertNotEquals(digest, DeviceCredentials.digest("ABCD1235"));
    }

    @Test
    void matchesRejectsNullOrMismatch() {
        String digest = DeviceCredentials.digest("code");
        assertTrue(DeviceCredentials.matches(digest, digest));
        assertFalse(DeviceCredentials.matches(digest, DeviceCredentials.digest("other")));
        assertFalse(DeviceCredentials.matches(null, digest));
        assertFalse(DeviceCredentials.matches(digest, null));
    }

    @Test
    void deviceNameDefaultIsApplied() {
        AgentDeviceProperties properties = new AgentDeviceProperties();
        assertEquals(3, properties.getMaxActivePairCodes());
        assertEquals(5 * 60, properties.getPairCodeTtl().toSeconds());
    }

    /**
     * 离线阈值不得小于两个心跳周期：配成 10s 会让每次轻微丢包都判离线，
     * 而 UI 把"离线"直接映射成"同步按钮不可用"。
     */
    @Test
    void offlineTtlIsFlooredAtTwoHeartbeats() {
        AgentDeviceProperties properties = new AgentDeviceProperties();
        properties.setHeartbeatInterval(java.time.Duration.ofSeconds(30));
        properties.setOfflineTtl(java.time.Duration.ofSeconds(10));
        assertEquals(60, properties.getOfflineTtl().toSeconds(),
                "offline ttl must be at least 2 heartbeats");
    }

    @Test
    void protocolRangeClamps() {
        AgentDeviceProperties properties = new AgentDeviceProperties();
        properties.setProtocolMin(2);
        properties.setProtocolMax(1);
        assertEquals(2, properties.getProtocolMax(), "max must not fall below min");
        assertTrue(properties.supportsProtocol(2));
        assertFalse(properties.supportsProtocol(1));
    }

    @Test
    void blankSecretReferenceIsNotNull() {
        // AgentDeviceService 的 register 要求公钥指纹非空。
        AgentDeviceService service = new AgentDeviceService(null);
        assertThrows(IllegalArgumentException.class,
                () -> service.register(1, "CODE", "", "windows", "10", "host", "1.0"));
        assertNotNull(service);
    }
}
