package com.labex.labexagent.sync;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;

import com.labex.labexagent.device.AgentDeviceService;
import java.time.Duration;
import java.time.Instant;
import java.util.List;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;

/** 会话状态机、单飞判定与超时扫描（FR-T-03、FR-T-06、FR-T-07）。 */
class SyncSessionRegistryTest {

    private SyncSessionRegistry registry;

    @BeforeEach
    void setUp() {
        registry = new SyncSessionRegistry(new SyncTriggerProperties());
    }

    /** 连点五次得到同一个会话（AC-T-07 的服务端一半）。 */
    @Test
    void repeatedBeginReturnsSameActiveSession() {
        SyncSessionRegistry.BeginResult first = registry.begin("dev-1", 42, 5);
        assertTrue(first.created(), "首次必须报告 created=true，否则 Controller 会跳过投递");
        for (int i = 0; i < 4; i++) {
            SyncSessionRegistry.BeginResult again = registry.begin("dev-1", 42, 5);
            assertFalse(again.created(),
                    "第 " + (i + 2) + " 次必须报告 created=false，否则会重复投递 sync.notify");
            assertTrue(first.session() == again.session(), "连点必须复用同一个会话");
        }
        assertEquals(1, registry.activeSessionCount());
    }

    /** 刚新建与连点复用的会话相位都是 NOTIFIED，必须靠 created 布尔区分。 */
    @Test
    void phaseAloneCannotDistinguishFreshFromReused() {
        SyncSessionRegistry.BeginResult fresh = registry.begin("dev-1", 42, 5);
        SyncSessionRegistry.BeginResult reused = registry.begin("dev-1", 42, 5);
        assertEquals(fresh.session().phase(), reused.session().phase());
        assertTrue(fresh.created());
        assertFalse(reused.created());
    }

    /** 已结束的会话允许被新会话替换，否则同步失败一次后按钮永久失效。 */
    @Test
    void finishedSessionIsReplacedByNextBegin() {
        SyncSession first = registry.begin("dev-1", 42, 5).session();
        first.markApplied(5, 0, 0);
        assertFalse(registry.hasActive("dev-1", 42));

        SyncSession second = registry.begin("dev-1", 42, 9).session();
        assertTrue(first != second, "终态会话必须被替换");
        assertEquals(SyncSessionRegistry.Phase.NOTIFIED, second.phase());
    }

    /** 不同设备互不影响：一台设备的同步不该挡住另一台。 */
    @Test
    void sessionsAreScopedByDeviceAndProject() {
        registry.begin("dev-1", 42, 1);
        registry.begin("dev-2", 42, 1);
        registry.begin("dev-1", 43, 1);
        assertEquals(3, registry.activeSessionCount());
    }

    /** 阶段推进顺序与响应字段。 */
    @Test
    void phasesProgressFromNotifiedToApplied() {
        SyncSession session = registry.begin("dev-1", 42, 3).session();
        assertEquals(SyncSessionRegistry.Phase.NOTIFIED, session.phase());

        session.markPulling(7);
        assertEquals(SyncSessionRegistry.Phase.PULLING, session.phase());
        assertEquals(7L, session.latestCursor());

        session.markApplied(7, 2, 1);
        assertEquals(SyncSessionRegistry.Phase.APPLIED, session.phase());
        assertEquals(7L, session.appliedCursor());
        assertEquals(2, session.conflicts());
        assertEquals(1, session.skipped());
    }

    /** sync.batch.complete 推进到 BATCH_COMPLETE 并释放分片缓存，保持活动态等待 sync.applied。 */
    @Test
    void batchCompleteAdvancesFromDeliveringAndClearsChunks() {
        SyncSession session = registry.begin("dev-1", 42, 3).session();
        session.markDelivering(sampleChunkedDelivery("hash-123"));
        assertEquals(SyncSessionRegistry.Phase.DELIVERING, session.phase());
        assertEquals(1, session.chunks().size());

        session.markBatchComplete("cs3-100", "hash-123");
        assertEquals(SyncSessionRegistry.Phase.BATCH_COMPLETE, session.phase());
        assertTrue(session.chunks().isEmpty(), "整包收齐校验后分片缓存应释放");
        assertTrue(registry.hasActive("dev-1", 42), "等待写盘期间仍属活动会话");
    }

    /** 游标只增不减：重复投递旧的 applied 不能让进度倒退。 */
    @Test
    void appliedCursorNeverGoesBackwards() {
        SyncSession session = registry.begin("dev-1", 42, 9).session();
        session.markApplied(9, 0, 0);
        session.markApplied(4, 0, 0);
        assertEquals(9L, session.appliedCursor());
    }

    /** 失败是终态，且保留原因供 status 展示。 */
    @Test
    void failureIsTerminalAndKeepsReason() {
        SyncSession session = registry.begin("dev-1", 42, 3).session();
        session.fail("下发失败：设备连接不可写");
        assertEquals(SyncSessionRegistry.Phase.FAILED, session.phase());
        assertEquals("下发失败：设备连接不可写", session.error());
        assertFalse(registry.hasActive("dev-1", 42));
    }

    /** 注入短超时后，定时扫描必须把滞留在 DELIVERING 的会话标为 FAILED 并给出超时原因。 */
    @Test
    void timedOutDeliveringSessionBecomesFailedWithReason() throws InterruptedException {
        SyncTriggerProperties shortProps = new SyncTriggerProperties();
        shortProps.setApplyTimeout(Duration.ofMillis(20));
        SyncSessionRegistry shortRegistry = new SyncSessionRegistry(shortProps);

        SyncSession session = shortRegistry.begin("dev-1", 42, 5).session();
        session.markDelivering(sampleChunkedDelivery("hash-timeout"));
        assertEquals(SyncSessionRegistry.Phase.DELIVERING, session.phase());

        Thread.sleep(45);
        shortRegistry.failTimedOutSessions();

        assertEquals(SyncSessionRegistry.Phase.FAILED, session.phase());
        assertNotNull(session.error());
        assertFalse(session.error().isBlank());
        assertTrue(session.error().contains("同步超时"), "实际错误：" + session.error());
        assertFalse(shortRegistry.hasActive("dev-1", 42));
    }

    /** 超时失败文案按配置秒数生成，且后续 sync.progress 不得覆盖 FAILED，已 APPLIED 会话也不受影响。 */
    @Test
    void timedOutSessionFormatsSecondsAndIgnoresLateProgress() {
        SyncSession timedOut = registry.begin("dev-1", 42, 5).session();
        timedOut.markDelivering(sampleChunkedDelivery("hash-1"));
        SyncSession completed = registry.begin("dev-2", 42, 5).session();
        completed.markApplied(5, 0, 0);

        registry.failTimedOutSessions(Instant.now().plusSeconds(125));

        assertEquals(SyncSessionRegistry.Phase.FAILED, timedOut.phase());
        assertEquals("同步超时：设备在 120 秒内没有回报", timedOut.error());
        timedOut.recordProgress(3, 10, "a.txt", "applying");
        assertEquals(SyncSessionRegistry.Phase.FAILED, timedOut.phase());
        assertEquals("同步超时：设备在 120 秒内没有回报", timedOut.error());
        assertEquals(SyncSessionRegistry.Phase.APPLIED, completed.phase(), "终态 APPLIED 不得被超时覆盖");
    }

    /** 按设备列会话（ack 只带 batch_id，需要反查）。 */
    @Test
    void findByDeviceReturnsAllSessionsOfOneDevice() {
        registry.begin("dev-1", 42, 1);
        registry.begin("dev-1", 43, 1);
        registry.begin("dev-2", 42, 1);
        assertEquals(2, registry.findByDevice("dev-1").size());
        assertEquals(0, registry.findByDevice("unknown").size());
    }

    /** 冲突可以逐条累计（sync.conflict 每条一次）。 */
    @Test
    void conflictsAccumulate() {
        SyncSession session = registry.begin("dev-1", 42, 1).session();
        session.recordConflict();
        session.recordConflict();
        assertEquals(2, session.conflicts());
    }

    /** 阶段取值契约。 */
    @Test
    void phaseValuesMatchStatusContract() {
        assertEquals("NOTIFIED", SyncSessionRegistry.Phase.NOTIFIED.name());
        assertEquals("PULLING", SyncSessionRegistry.Phase.PULLING.name());
        assertEquals("DELIVERING", SyncSessionRegistry.Phase.DELIVERING.name());
        assertEquals("BATCH_COMPLETE", SyncSessionRegistry.Phase.BATCH_COMPLETE.name());
        assertEquals("APPLIED", SyncSessionRegistry.Phase.APPLIED.name());
        assertEquals("FAILED", SyncSessionRegistry.Phase.FAILED.name());
        assertEquals(AgentDeviceService.STATUS_ACTIVE, "active");
    }

    /** 会话清理只删超期条目。 */
    @Test
    void purgeKeepsFreshSessions() {
        SyncSession session = registry.begin("dev-1", 42, 1).session();
        assertNotNull(session);
        registry.purgeExpired();
        assertNotNull(registry.find("dev-1", 42));
        assertNull(registry.find("dev-2", 42));
    }

    private static SyncDeliveryService.Delivery sampleChunkedDelivery(String packageHash) {
        return new SyncDeliveryService.Delivery(
                SyncChannel.WSS_CHUNKED,
                null,
                List.of(new SyncChunk("42", "cs3-100", 0, 1, "", "00000000")),
                null,
                100L,
                3L,
                1,
                42,
                packageHash,
                false,
                new SyncDeliveryService.Cursor(3L, null, ""));
    }
}
