package com.labex.labexagent.sync;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.labex.labexagent.device.DeviceMessageSender;
import com.labex.labexagent.device.DeviceSessionRegistry;
import com.labex.labexagent.device.AgentDeviceProperties;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;

/**
 * 离线排队与单飞的语义（FR-T-05、FR-T-07）。
 *
 * <p>这里测的是"设备不在线时会发生什么"——这条路径在真实环境里最难手工验证
 * （要先拔网线再点同步），而它的错误表现是"点了没反应"，用户无法自行判断。
 */
class SyncNotifyServiceTest {

    private SyncNotifyService notifier;
    private DeviceSessionRegistry registry;

    @BeforeEach
    void setUp() {
        AgentDeviceProperties deviceProperties = new AgentDeviceProperties();
        registry = new DeviceSessionRegistry(deviceProperties);
        SyncTriggerProperties triggerProperties = new SyncTriggerProperties();
        DeviceMessageSender sender = new DeviceMessageSender(new ObjectMapper(), registry);
        notifier = new SyncNotifyService(sender, triggerProperties);
    }

    /** 设备不在线 → 通知入队，返回 queued=true（UI 必须显示"已排队"）。 */
    @Test
    void offlineDeviceQueuesNotification() {
        SyncNotifyService.NotifyOutcome outcome = notifier.notify("dev-1", 42, "42", 7, 3);

        assertTrue(outcome.queued(), "离线设备必须排队而不是假装投递成功");
        assertFalse(outcome.delivered());
        assertEquals(1, outcome.queueDepth());
        assertEquals(1, notifier.pendingCount("dev-1"));
    }

    /** 同一 workspace 重复排队只保留一条：连点同步不该把队列撑大。 */
    @Test
    void repeatedNotifyForSameWorkspaceKeepsOneEntry() {
        notifier.notify("dev-1", 42, "42", 7, 3);
        notifier.notify("dev-1", 42, "42", 9, 4);
        notifier.notify("dev-1", 42, "42", 11, 5);

        assertEquals(1, notifier.queueDepth("dev-1"));
        // 保留的是最新游标：用旧游标重放会让 daemon 拉一段已经不需要的内容。
        var drained = notifier.drain("dev-1");
        assertEquals(1, drained.size());
        assertEquals(11L, drained.get(0).latestCursor());
    }

    /** 不同 workspace 各自排队，互不覆盖。 */
    @Test
    void differentWorkspacesQueueIndependently() {
        notifier.notify("dev-1", 42, "42", 7, 1);
        notifier.notify("dev-1", 43, "43", 5, 2);

        assertEquals(2, notifier.queueDepth("dev-1"));
        assertEquals(2, notifier.drain("dev-1").size());
        assertEquals(0, notifier.queueDepth("dev-1"), "取走后队列必须清空，否则上线会重复投递");
    }

    /** 队列长度有上限：淘汰最旧的，不拒绝新的。 */
    @Test
    void queueEvictsOldestBeyondLimit() {
        SyncTriggerProperties small = new SyncTriggerProperties();
        small.setMaxQueuedPerDevice(2);
        DeviceMessageSender sender = new DeviceMessageSender(new ObjectMapper(), registry);
        SyncNotifyService limited = new SyncNotifyService(sender, small);

        limited.notify("dev-1", 1, "1", 1, 1);
        limited.notify("dev-1", 2, "2", 2, 1);
        limited.notify("dev-1", 3, "3", 3, 1);

        assertEquals(2, limited.queueDepth("dev-1"));
        var drained = limited.drain("dev-1");
        assertEquals(2, drained.size());
        assertEquals(2, drained.get(0).projectId(), "最旧的 project 1 应被淘汰");
        assertEquals(3, drained.get(1).projectId());
    }

    /** 过期项被清理并记日志（FR-T-05 的 TTL）。 */
    @Test
    void expiredQueueEntriesArePurged() {
        SyncTriggerProperties shortTtl = new SyncTriggerProperties();
        shortTtl.setOfflineQueueTtl(java.time.Duration.ofMillis(1));
        DeviceMessageSender sender = new DeviceMessageSender(new ObjectMapper(), registry);
        SyncNotifyService expiring = new SyncNotifyService(sender, shortTtl);

        expiring.notify("dev-1", 42, "42", 3, 1);
        try {
            Thread.sleep(20);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
        }
        expiring.purgeExpired();

        assertEquals(0, expiring.queueDepth("dev-1"));
    }

    /** 队列按设备隔离：A 的待办不能出现在 B 的 hello_ack 里。 */
    @Test
    void queuesAreIsolatedPerDevice() {
        notifier.notify("dev-1", 42, "42", 3, 1);
        assertEquals(1, notifier.pendingCount("dev-1"));
        assertEquals(0, notifier.pendingCount("dev-2"));
    }
}
