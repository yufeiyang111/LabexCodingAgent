package com.labex.labexagent.sync;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.mockito.ArgumentMatchers.any;
import static org.mockito.ArgumentMatchers.eq;
import static org.mockito.Mockito.mock;
import static org.mockito.Mockito.when;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.put;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.labex.entity.AgentChangeSet;
import com.labex.entity.AgentDevice;
import com.labex.entity.AgentDeviceSyncCursor;
import com.labex.entity.AgentFileChange;
import com.labex.entity.AgentProjectSyncSetting;
import com.labex.entity.StudentProject;
import com.labex.labexagent.device.AgentDeviceProperties;
import com.labex.labexagent.device.AgentDeviceService;
import com.labex.labexagent.device.DeviceMessageSender;
import com.labex.labexagent.device.DeviceSessionRegistry;
import com.labex.labexagent.diff.DiffService;
import com.labex.labexagent.diff.GitSnapshotService;
import com.labex.labexagent.service.AgentTaskService;
import com.labex.mapper.AgentChangeSetMapper;
import com.labex.mapper.AgentDeviceSyncCursorMapper;
import com.labex.mapper.AgentFileChangeMapper;
import com.labex.mapper.AgentProjectSyncSettingMapper;
import com.labex.service.StudentProjectService;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Path;
import java.security.Principal;
import java.time.Instant;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicLong;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.springframework.http.MediaType;
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.test.web.servlet.setup.MockMvcBuilders;
import org.springframework.transaction.support.TransactionSynchronization;
import org.springframework.transaction.support.TransactionSynchronizationManager;
import org.springframework.web.socket.TextMessage;
import org.springframework.web.socket.WebSocketSession;

/**
 * FR-T-04 / AC-T-04：L2 自动同步开关、change-set 事务提交后触发、关闭即时生效、
 * 连续 N 次失败自动降级回 L1 并透出可读错误。
 */
class SyncAutoTriggerServiceTest {

    private static final int USER_ID = 1;
    private static final int PROJECT_ID = 42;
    private static final Principal USER_PRINCIPAL = () -> "1";

    @TempDir
    Path tempDir;

    private ObjectMapper objectMapper;
    private SyncTriggerProperties triggerProperties;
    private DeviceSessionRegistry deviceSessions;
    private SyncNotifyService notifyService;
    private SyncSessionRegistry syncSessions;
    private SyncWorkspaceService workspaceService;
    private SyncAutoTriggerService autoTriggerService;
    private SyncDeviceMessageHandler handler;
    private MockMvc mockMvc;
    private CopyOnWriteArrayList<String> deliveredMessages;
    private AtomicLong latestCursor;
    private AtomicInteger changeSetSeq;
    private AgentDevice activeDevice;
    private String activeTicketId;

    @BeforeEach
    void setUp() throws Exception {
        if (com.baomidou.mybatisplus.core.metadata.TableInfoHelper.getTableInfo(AgentDeviceSyncCursor.class) == null) {
            com.baomidou.mybatisplus.core.metadata.TableInfoHelper.initTableInfo(
                    new org.apache.ibatis.builder.MapperBuilderAssistant(
                            new com.baomidou.mybatisplus.core.MybatisConfiguration(), ""),
                    AgentDeviceSyncCursor.class);
        }
        objectMapper = new ObjectMapper();
        latestCursor = new AtomicLong(0L);
        changeSetSeq = new AtomicInteger(0);
        deliveredMessages = new CopyOnWriteArrayList<>();

        AgentProjectSyncSettingMapper settingMapper = SyncSettingMapperStub.create(PROJECT_ID);
        StudentProjectService projectService = mock(StudentProjectService.class);
        StudentProject project = new StudentProject();
        project.setProjectId(PROJECT_ID);
        project.setStudentId(USER_ID);
        project.setWorkspacePath(tempDir.toString());
        when(projectService.getOwnedProject(USER_ID, PROJECT_ID)).thenReturn(project);

        AgentChangeSetMapper changeSetMapper = mock(AgentChangeSetMapper.class);
        when(changeSetMapper.selectObjs(any())).thenAnswer(inv -> {
            long cursor = latestCursor.get();
            return cursor <= 0 ? List.of() : List.of(cursor);
        });
        when(changeSetMapper.selectCount(any())).thenAnswer(inv -> Math.max(0L, latestCursor.get()));

        AgentDeviceSyncCursorMapper cursorMapper = mock(AgentDeviceSyncCursorMapper.class);
        when(cursorMapper.selectOne(any())).thenReturn(null);
        when(cursorMapper.selectList(any())).thenReturn(List.of());

        AgentDeviceService deviceService = mock(AgentDeviceService.class);
        AgentDevice device = new AgentDevice();
        device.setId(1L);
        device.setDeviceId("dev-1");
        device.setUserId(USER_ID);
        device.setDeviceName("Laptop");
        device.setStatus(AgentDeviceService.STATUS_ACTIVE);
        this.activeDevice = device;
        when(deviceService.listByUser(USER_ID)).thenReturn(List.of(device));
        when(deviceService.findByDeviceId("dev-1")).thenReturn(device);

        deviceSessions = new DeviceSessionRegistry(new AgentDeviceProperties());
        DeviceMessageSender sender = new DeviceMessageSender(objectMapper, deviceSessions);
        triggerProperties = new SyncTriggerProperties();
        triggerProperties.setAutoSyncMaxConsecutiveFailures(3);
        notifyService = new SyncNotifyService(sender, triggerProperties);
        syncSessions = new SyncSessionRegistry(triggerProperties);
        workspaceService = new SyncWorkspaceService(
                projectService, deviceService, cursorMapper, changeSetMapper, deviceSessions);
        autoTriggerService = new SyncAutoTriggerService(
                settingMapper, workspaceService, notifyService, syncSessions, triggerProperties);
        handler = new SyncDeviceMessageHandler(workspaceService, mock(SyncDeliveryService.class),
                mock(SyncBatchSender.class), syncSessions, new SyncTransportProperties(), autoTriggerService);
        mockMvc = MockMvcBuilders.standaloneSetup(
                new SyncTriggerController(workspaceService, notifyService, syncSessions, autoTriggerService)).build();

        activeTicketId = deviceSessions.issue(device);
        deviceSessions.attach(activeTicketId, mockWsSession("ws-1"));
    }

    @AfterEach
    void cleanupTxSync() {
        if (TransactionSynchronizationManager.isSynchronizationActive()) {
            TransactionSynchronizationManager.clearSynchronization();
        }
        TransactionSynchronizationManager.setActualTransactionActive(false);
    }

    /** AC-T-04：开启 L2 后 Agent 改动完成即自动触发同步；关闭 L1 后立刻停止触发。 */
    @Test
    void acT04EnableL2TriggersAutoSyncOnChangeSetCommitAndDisableStopsImmediately() throws Exception {
        // 1. 通过 HTTP 接口开启 L2
        JsonNode enabled = putSettings("L2").path("data");
        assertEquals("L2", enabled.path("syncTier").asText());
        assertTrue(enabled.path("autoSyncEnabled").asBoolean());

        // 2. 通过 DiffService 落地变更（模拟 Agent 修改文件并提交 change-set）
        DiffService diffService = createDiffServiceForTempProject();
        StudentProject project = new StudentProject();
        project.setProjectId(PROJECT_ID);
        project.setStudentId(USER_ID);
        project.setWorkspacePath(tempDir.toString());

        diffService.stageAndApply(USER_ID, project, "conv-1", 101L, "src/Main.java", "", "class Main {}");

        assertEquals(1, deliveredMessages.size(), "开启 L2 后修改完成应自动投递一次 sync.notify");
        JsonNode firstPush = objectMapper.readTree(deliveredMessages.get(0));
        assertEquals("sync.notify", firstPush.path("type").asText());
        assertEquals("42", firstPush.path("payload").path("workspace_id").asText());
        assertEquals(1L, firstPush.path("payload").path("latest_cursor").asLong());

        // 完成这次同步
        handler.onMessage("dev-1", "sync.applied", objectMapper.readTree(
                "{\"workspace_id\":\"42\",\"applied_cursor\":1,\"conflicts\":[]}"));

        // 3. 关闭 L2（切回 L1）
        JsonNode disabled = putSettings("L1").path("data");
        assertEquals("L1", disabled.path("syncTier").asText());
        assertFalse(disabled.path("autoSyncEnabled").asBoolean());

        // 4. 再次通过 DiffService 修改代码：不得再自动发送 sync.notify
        diffService.stageAndApply(USER_ID, project, "conv-1", 102L, "src/Main.java", "class Main {}", "class Main { int a; }");
        assertEquals(1, deliveredMessages.size(), "关闭 L2 后应立即停止自动同步");
    }

    /** 事务提交先后关系：事务内调用钩子不发通知；afterCommit 才发；回滚绝不发。 */
    @Test
    void notifiesOnlyAfterTransactionCommitAndSkipsOnRollback() {
        autoTriggerService.updateSetting(USER_ID, PROJECT_ID, "L2");
        latestCursor.set(10L);

        TransactionSynchronizationManager.initSynchronization();
        TransactionSynchronizationManager.setActualTransactionActive(true);
        autoTriggerService.onChangeSetCommitted(USER_ID, PROJECT_ID);

        assertEquals(0, deliveredMessages.size(), "事务提交前绝不能发 sync.notify，否则 daemon 回拉读不到未提交数据");

        for (TransactionSynchronization sync : TransactionSynchronizationManager.getSynchronizations()) {
            sync.afterCommit();
            sync.afterCompletion(TransactionSynchronization.STATUS_COMMITTED);
        }
        TransactionSynchronizationManager.clearSynchronization();
        TransactionSynchronizationManager.setActualTransactionActive(false);

        assertEquals(1, deliveredMessages.size(), "事务真正提交后应立即派发 sync.notify");

        // 回滚场景：事务内写入回滚后绝不触发通知
        latestCursor.set(11L);
        TransactionSynchronizationManager.initSynchronization();
        TransactionSynchronizationManager.setActualTransactionActive(true);
        autoTriggerService.onChangeSetCommitted(USER_ID, PROJECT_ID);
        for (TransactionSynchronization sync : TransactionSynchronizationManager.getSynchronizations()) {
            sync.afterCompletion(TransactionSynchronization.STATUS_ROLLED_BACK);
        }
        TransactionSynchronizationManager.clearSynchronization();
        TransactionSynchronizationManager.setActualTransactionActive(false);

        assertEquals(1, deliveredMessages.size(), "事务回滚后禁止向设备发送 sync.notify");
    }

    /** 设备离线时 L2 通过既有 DevicePendingNotifier 入队；关闭 L2 时即时清掉排队，重连不再消费。 */
    @Test
    void disableL2ImmediatelyClearsQueuedOfflineNotifications() throws IOException {
        deviceSessions.release(activeTicketId, "test offline");
        autoTriggerService.updateSetting(USER_ID, PROJECT_ID, "L2");
        latestCursor.set(20L);

        autoTriggerService.onChangeSetCommitted(USER_ID, PROJECT_ID);
        assertEquals(1, notifyService.pendingCount("dev-1"), "设备离线 + L2 应复用 DevicePendingNotifier 入队");

        // 关闭自动同步后队列立刻被清空
        autoTriggerService.updateSetting(USER_ID, PROJECT_ID, "L1");
        assertEquals(0, notifyService.pendingCount("dev-1"), "关闭 L2 后离线队列中待发通知应立刻清除");

        // 设备重新上线 flush 时不该补发已取消的通知
        String nextTicket = deviceSessions.issue(activeDevice);
        deviceSessions.attach(nextTicket, mockWsSession("ws-2"));
        int flushed = notifyService.flush("dev-1");
        assertEquals(0, flushed);
        assertEquals(0, deliveredMessages.size());
    }

    /** 连续 N 次（可配置）自动同步失败后自动降级回 L1，status.error 展示原因且绝不无限重试。 */
    @Test
    void consecutiveFailuresDowngradeToL1AndExposeReadableStatusErrorWithoutInfiniteRetry() throws Exception {
        autoTriggerService.updateSetting(USER_ID, PROJECT_ID, "L2");

        // 模拟 3 次不同变更触发的自动同步依次失败（两次 sync.failed + 一次 applyTimeout 超时）
        for (int attempt = 1; attempt <= 2; attempt++) {
            latestCursor.set(attempt);
            autoTriggerService.onChangeSetCommitted(USER_ID, PROJECT_ID);
            handler.onMessage("dev-1", "sync.failed", objectMapper.readTree(
                    "{\"workspace_id\":\"42\",\"reason\":\"本地磁盘只读 #" + attempt + "\"}"));

            SyncAutoTriggerService.SettingSnapshot mid = autoTriggerService.findSetting(PROJECT_ID);
            assertEquals("L2", mid.syncTier());
            assertEquals(attempt, mid.consecutiveFailures());
            assertFalse(mid.downgraded());
        }
        assertEquals(2, deliveredMessages.size(), "前两次失败后绝不得自旋无限重发 notify");

        // 第 3 次通过超时扫描触发 FAILED
        latestCursor.set(3L);
        autoTriggerService.onChangeSetCommitted(USER_ID, PROJECT_ID);
        triggerProperties.setApplyTimeout(java.time.Duration.ofMillis(1));
        syncSessions.failTimedOutSessions(Instant.now().plusSeconds(1));

        SyncAutoTriggerService.SettingSnapshot downgraded = autoTriggerService.findSetting(PROJECT_ID);
        assertEquals("L1", downgraded.syncTier(), "达到连续失败阈值后必须自动降级为 L1");
        assertTrue(downgraded.downgraded());
        assertEquals(3, downgraded.consecutiveFailures());
        assertNotNull(downgraded.lastAutoSyncError());
        assertTrue(downgraded.lastAutoSyncError().contains("自动同步连续失败 3 次"));

        // GET /sync/42/status 的 error 必须给出可读原因且返回降级标志
        JsonNode status = getJson("/sync/42/status").path("data");
        assertEquals("failed", status.path("phase").asText());
        assertEquals("L1", status.path("syncTier").asText());
        assertTrue(status.path("autoSyncDowngraded").asBoolean());
        assertTrue(status.path("error").asText().contains("自动同步连续失败 3 次"));

        // 降级回 L1 之后再产生新改动，不再自动触发，也没有无限重试
        int pushesBeforeNewEdit = deliveredMessages.size();
        latestCursor.set(4L);
        autoTriggerService.onChangeSetCommitted(USER_ID, PROJECT_ID);
        assertEquals(pushesBeforeNewEdit, deliveredMessages.size(), "已自动降级为 L1 后不得继续自动同步");
    }

    private DiffService createDiffServiceForTempProject() {
        StudentProjectService projectService = mock(StudentProjectService.class);
        AgentTaskService taskService = mock(AgentTaskService.class);
        AgentFileChangeMapper fileChangeMapper = mock(AgentFileChangeMapper.class);
        GitSnapshotService snapshotService = mock(GitSnapshotService.class);
        when(snapshotService.capture(any(), any(), any())).thenReturn(
                new GitSnapshotService.Snapshot(false, "", "unavailable", "no snapshot"));

        Map<String, AgentFileChange> fileChanges = new java.util.concurrent.ConcurrentHashMap<>();
        when(taskService.getOrCreateOpenChangeSet(eq(USER_ID), eq(PROJECT_ID), any(), any())).thenAnswer(inv -> {
            long id = changeSetSeq.incrementAndGet();
            latestCursor.set(id);
            AgentChangeSet cs = new AgentChangeSet();
            cs.setChangeSetId(id);
            cs.setProjectId(PROJECT_ID);
            cs.setStudentId(USER_ID);
            cs.setStatus("pending");
            return cs;
        });
        when(fileChangeMapper.insert(any(AgentFileChange.class))).thenAnswer(inv -> {
            AgentFileChange row = inv.getArgument(0);
            fileChanges.put(row.getChangeId(), row);
            return 1;
        });
        when(fileChangeMapper.selectOne(any())).thenAnswer(inv -> fileChanges.values().stream()
                .filter(item -> "pending".equals(item.getStatus()))
                .reduce((first, second) -> second)
                .orElse(null));
        when(fileChangeMapper.updateById(any(AgentFileChange.class))).thenAnswer(inv -> {
            AgentFileChange row = inv.getArgument(0);
            fileChanges.put(row.getChangeId(), row);
            return 1;
        });

        DiffService diffService = new DiffService(projectService, taskService, fileChangeMapper, snapshotService);
        // 通过真实自动注入路径的等价 setter 接入（测试无 Spring 容器）
        try {
            var setter = DiffService.class.getDeclaredMethod("setSyncAutoTriggerService", SyncAutoTriggerService.class);
            setter.setAccessible(true);
            setter.invoke(diffService, autoTriggerService);
        } catch (Exception e) {
            throw new IllegalStateException(e);
        }
        return diffService;
    }

    private WebSocketSession mockWsSession(String id) throws IOException {
        WebSocketSession ws = mock(WebSocketSession.class);
        when(ws.getId()).thenReturn(id);
        when(ws.isOpen()).thenReturn(true);
        org.mockito.Mockito.doAnswer(inv -> {
            deliveredMessages.add(((TextMessage) inv.getArgument(0)).getPayload());
            return null;
        }).when(ws).sendMessage(any(TextMessage.class));
        return ws;
    }

    private JsonNode putSettings(String tier) throws Exception {
        String res = mockMvc.perform(put("/sync/42/settings").principal(USER_PRINCIPAL)
                        .contentType(MediaType.APPLICATION_JSON).content("{\"syncTier\":\"" + tier + "\"}"))
                .andReturn().getResponse().getContentAsString(StandardCharsets.UTF_8);
        return objectMapper.readTree(res);
    }

    private JsonNode getJson(String path) throws Exception {
        String res = mockMvc.perform(get(path).principal(USER_PRINCIPAL))
                .andReturn().getResponse().getContentAsString(StandardCharsets.UTF_8);
        return objectMapper.readTree(res);
    }
}
