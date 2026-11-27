package com.labex.labexagent.sync;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.mockito.ArgumentMatchers.any;
import static org.mockito.ArgumentMatchers.eq;
import static org.mockito.Mockito.mock;
import static org.mockito.Mockito.when;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.post;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.put;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.labex.entity.AgentChangeSet;
import com.labex.entity.AgentDevice;
import com.labex.entity.AgentDeviceSyncCursor;
import com.labex.entity.AgentFileChange;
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
import com.labex.service.StudentProjectService;
import java.nio.charset.StandardCharsets;
import java.nio.file.Path;
import java.security.Principal;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.atomic.AtomicLong;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.springframework.http.MediaType;
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.test.web.servlet.setup.MockMvcBuilders;
import org.springframework.web.socket.TextMessage;
import org.springframework.web.socket.WebSocketSession;

/**
 * FR-T-04 进阶契约：所有权校验、手动同步不干扰自动失败计数、
 * 无实质变更不误发通知、离线排队不计失败、关闭后在途失效 auto notify 忽略。
 */
class SyncAutoTriggerFailureSemanticsTest {

    private static final int USER_ID = 1;
    private static final int OTHER_USER_ID = 2;
    private static final int PROJECT_ID = 42;
    private static final Principal OWNER_PRINCIPAL = () -> "1";
    private static final Principal OTHER_PRINCIPAL = () -> "2";

    @TempDir
    Path tempDir;

    private ObjectMapper objectMapper;
    private DeviceSessionRegistry deviceSessions;
    private SyncNotifyService notifyService;
    private SyncSessionRegistry syncSessions;
    private SyncWorkspaceService workspaceService;
    private SyncAutoTriggerService autoTriggerService;
    private SyncDeviceMessageHandler handler;
    private MockMvc mockMvc;
    private CopyOnWriteArrayList<String> deliveredMessages;
    private AtomicLong latestCursor;
    private AgentDeviceSyncCursor storedCursor;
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
        deliveredMessages = new CopyOnWriteArrayList<>();
        storedCursor = null;

        StudentProjectService projectService = mock(StudentProjectService.class);
        StudentProject owned = new StudentProject();
        owned.setProjectId(PROJECT_ID);
        owned.setStudentId(USER_ID);
        owned.setWorkspacePath(tempDir.toString());
        when(projectService.getOwnedProject(USER_ID, PROJECT_ID)).thenReturn(owned);
        when(projectService.getOwnedProject(OTHER_USER_ID, PROJECT_ID)).thenReturn(null);

        AgentChangeSetMapper changeSetMapper = mock(AgentChangeSetMapper.class);
        when(changeSetMapper.selectObjs(any())).thenAnswer(inv -> {
            long c = latestCursor.get();
            return c <= 0 ? List.of() : List.of(c);
        });
        when(changeSetMapper.selectCount(any())).thenAnswer(inv -> {
            long applied = storedCursor == null ? 0L : storedCursor.getAppliedCursor();
            return Math.max(0L, latestCursor.get() - applied);
        });

        AgentDeviceSyncCursorMapper cursorMapper = mock(AgentDeviceSyncCursorMapper.class);
        when(cursorMapper.selectOne(any())).thenAnswer(inv -> storedCursor);
        when(cursorMapper.selectList(any())).thenAnswer(inv -> storedCursor == null ? List.of() : List.of(storedCursor));
        when(cursorMapper.insert(any())).thenAnswer(inv -> {
            storedCursor = inv.getArgument(0);
            return 1;
        });

        AgentDeviceService deviceService = mock(AgentDeviceService.class);
        AgentDevice device = new AgentDevice();
        device.setId(1L);
        device.setDeviceId("dev-1");
        device.setUserId(USER_ID);
        device.setDeviceName("Desktop");
        device.setStatus(AgentDeviceService.STATUS_ACTIVE);
        when(deviceService.listByUser(USER_ID)).thenReturn(List.of(device));
        when(deviceService.findByDeviceId("dev-1")).thenReturn(device);

        deviceSessions = new DeviceSessionRegistry(new AgentDeviceProperties());
        DeviceMessageSender sender = new DeviceMessageSender(objectMapper, deviceSessions);
        SyncTriggerProperties props = new SyncTriggerProperties();
        props.setAutoSyncMaxConsecutiveFailures(3);
        notifyService = new SyncNotifyService(sender, props);
        syncSessions = new SyncSessionRegistry(props);
        workspaceService = new SyncWorkspaceService(projectService, deviceService, cursorMapper, changeSetMapper, deviceSessions);
        autoTriggerService = new SyncAutoTriggerService(
                SyncSettingMapperStub.create(PROJECT_ID), workspaceService, notifyService, syncSessions, props);
        AgentSyncFeedService feedService = mock(AgentSyncFeedService.class);
        when(feedService.fetch(any(), any(), any(), any(), any(), any())).thenReturn(
                new AgentSyncFeed(List.of(), List.of(),
                        new AgentSyncFeed.Cursor(0L, "2026-11-28T00:00:00", ""), false, false, false));
        SyncTransportProperties transportProperties = new SyncTransportProperties();
        SyncDeliveryService deliveryService = new SyncDeliveryService(
                feedService, new SyncPackageService(transportProperties, objectMapper), transportProperties);
        SyncBatchSender batchSender = mock(SyncBatchSender.class);
        when(batchSender.deliver(any(), any(), any(), any())).thenReturn(true);
        handler = new SyncDeviceMessageHandler(workspaceService, deliveryService,
                batchSender, syncSessions, transportProperties, autoTriggerService);
        mockMvc = MockMvcBuilders.standaloneSetup(
                new SyncTriggerController(workspaceService, notifyService, syncSessions, autoTriggerService)).build();

        activeTicketId = deviceSessions.issue(device);
        WebSocketSession ws = mock(WebSocketSession.class);
        when(ws.getId()).thenReturn("ws-1");
        when(ws.isOpen()).thenReturn(true);
        org.mockito.Mockito.doAnswer(inv -> {
            deliveredMessages.add(((TextMessage) inv.getArgument(0)).getPayload());
            return null;
        }).when(ws).sendMessage(any(TextMessage.class));
        deviceSessions.attach(activeTicketId, ws);
    }

    @Test
    void enforcesProjectOwnershipOnSettingsGetAndPut() throws Exception {
        JsonNode unauthorizedGet = json(mockMvc.perform(get("/sync/42/settings").principal(OTHER_PRINCIPAL))
                .andReturn().getResponse().getContentAsString(StandardCharsets.UTF_8));
        assertEquals(-1105, unauthorizedGet.path("code").asInt());

        JsonNode unauthorizedPut = json(mockMvc.perform(put("/sync/42/settings").principal(OTHER_PRINCIPAL)
                        .contentType(MediaType.APPLICATION_JSON).content("{\"syncTier\":\"L2\"}"))
                .andReturn().getResponse().getContentAsString(StandardCharsets.UTF_8));
        assertEquals(-1105, unauthorizedPut.path("code").asInt());
        assertEquals("L1", autoTriggerService.findSetting(PROJECT_ID).syncTier());
    }

    @Test
    void manualSyncDoesNotResetOrIncrementAutoFailureCountAndAutoSuccessResetsCount() throws Exception {
        autoTriggerService.updateSetting(USER_ID, PROJECT_ID, "L2");

        // 1-2：两次自动失败 -> failures = 2，仍保持 L2
        for (int i = 1; i <= 2; i++) {
            latestCursor.set(i);
            autoTriggerService.onChangeSetCommitted(USER_ID, PROJECT_ID);
            handler.onMessage("dev-1", "sync.failed", objectMapper.readTree(
                    "{\"workspace_id\":\"42\",\"trigger\":\"auto\",\"reason\":\"disk err " + i + "\"}"));
        }
        assertEquals(2, autoTriggerService.findSetting(PROJECT_ID).consecutiveFailures());

        // 用户在 L2 下手动触发同步并成功 -> 绝不清零自动连续失败计数！
        latestCursor.set(3L);
        mockMvc.perform(post("/sync/42/pull").principal(OWNER_PRINCIPAL)).andReturn();
        handler.onMessage("dev-1", "sync.pull", objectMapper.readTree(
                "{\"workspace_id\":\"42\",\"from_cursor\":0,\"trigger\":\"manual\"}"));
        storedCursor = cursorWith(3L);
        handler.onMessage("dev-1", "sync.applied", objectMapper.readTree(
                "{\"workspace_id\":\"42\",\"applied_cursor\":3,\"conflicts\":[]}"));
        assertEquals(2, autoTriggerService.findSetting(PROJECT_ID).consecutiveFailures(),
                "手动同步成功不得清零 L2 自动连续失败计数");

        // 用户手动触发失败 -> 绝不递增自动连续失败计数，也不提前降级！
        mockMvc.perform(post("/sync/42/pull").principal(OWNER_PRINCIPAL)).andReturn();
        handler.onMessage("dev-1", "sync.failed", objectMapper.readTree(
                "{\"workspace_id\":\"42\",\"trigger\":\"manual\",\"reason\":\"user aborted\"}"));
        assertEquals(2, autoTriggerService.findSetting(PROJECT_ID).consecutiveFailures());
        assertEquals("L2", autoTriggerService.findSetting(PROJECT_ID).syncTier());

        // 来一次真正成功的自动同步 -> 计数清零
        latestCursor.set(4L);
        autoTriggerService.onChangeSetCommitted(USER_ID, PROJECT_ID);
        handler.onMessage("dev-1", "sync.pull", objectMapper.readTree(
                "{\"workspace_id\":\"42\",\"from_cursor\":3,\"trigger\":\"auto\"}"));
        storedCursor = cursorWith(4L);
        handler.onMessage("dev-1", "sync.applied", objectMapper.readTree(
                "{\"workspace_id\":\"42\",\"applied_cursor\":4,\"conflicts\":[]}"));
        assertEquals(0, autoTriggerService.findSetting(PROJECT_ID).consecutiveFailures());

        // 设备离线排队不计失败，甚至连续 5 次离线改动都不触发降级
        deviceSessions.release(activeTicketId, "offline");
        for (long c = 5L; c <= 8L; c++) {
            latestCursor.set(c);
            autoTriggerService.onChangeSetCommitted(USER_ID, PROJECT_ID);
        }
        assertEquals(0, autoTriggerService.findSetting(PROJECT_ID).consecutiveFailures());
        assertEquals("L2", autoTriggerService.findSetting(PROJECT_ID).syncTier());
    }

    @Test
    void doesNotEmitNotifyWhenNoRealChangeAndClearsErrorAfterReEnablingL2() throws Exception {
        autoTriggerService.updateSetting(USER_ID, PROJECT_ID, "L2");
        latestCursor.set(1L);
        storedCursor = cursorWith(1L);

        // 游标已追平且 pending == 0：无实际待同步改动不得误发 sync.notify
        autoTriggerService.onChangeSetCommitted(USER_ID, PROJECT_ID);
        assertEquals(0, deliveredMessages.size());

        // DiffService 对同内容 modify（无实质修改）也不误发自动通知
        AgentTaskService taskService = mock(AgentTaskService.class);
        AgentChangeSet cs = new AgentChangeSet();
        cs.setChangeSetId(2L);
        when(taskService.getOrCreateOpenChangeSet(USER_ID, PROJECT_ID, "conv", 10L)).thenReturn(cs);
        AgentFileChangeMapper fileMapper = mock(AgentFileChangeMapper.class);
        Map<String, AgentFileChange> saved = new java.util.concurrent.ConcurrentHashMap<>();
        when(fileMapper.insert(any())).thenAnswer(inv -> {
            AgentFileChange row = inv.getArgument(0);
            saved.put(row.getChangeId(), row);
            return 1;
        });
        when(fileMapper.selectOne(any())).thenAnswer(inv -> saved.values().stream().findFirst().orElse(null));
        GitSnapshotService snapshots = mock(GitSnapshotService.class);
        when(snapshots.capture(any(), any(), any())).thenReturn(
                new GitSnapshotService.Snapshot(false, "", "unavailable", "none"));
        java.nio.file.Files.writeString(tempDir.resolve("Same.txt"), "unchanged");
        DiffService diffService = new DiffService(mock(StudentProjectService.class), taskService, fileMapper, snapshots);
        var setter = DiffService.class.getDeclaredMethod("setSyncAutoTriggerService", SyncAutoTriggerService.class);
        setter.setAccessible(true);
        setter.invoke(diffService, autoTriggerService);

        StudentProject project = new StudentProject();
        project.setProjectId(PROJECT_ID);
        project.setStudentId(USER_ID);
        project.setWorkspacePath(tempDir.toString());
        diffService.stageAndApply(USER_ID, project, "conv", 10L, "Same.txt", "unchanged", "unchanged", "modify");
        assertEquals(0, deliveredMessages.size(), "前后内容一致的无实质修改不得误发 sync.notify");

        // 连续 3 次自动失败降级后，用户重新切回 L2：旧的自动降级内存错误与标志必须彻底刷新清空
        for (int attempt = 1; attempt <= 3; attempt++) {
            latestCursor.set(10L + attempt);
            autoTriggerService.onChangeSetCommitted(USER_ID, PROJECT_ID);
            handler.onMessage("dev-1", "sync.failed", objectMapper.readTree(
                    "{\"workspace_id\":\"42\",\"trigger\":\"auto\",\"reason\":\"fail-" + attempt + "\"}"));
        }
        assertEquals("L1", autoTriggerService.findSetting(PROJECT_ID).syncTier());

        mockMvc.perform(put("/sync/42/settings").principal(OWNER_PRINCIPAL)
                        .contentType(MediaType.APPLICATION_JSON).content("{\"syncTier\":\"L2\"}"))
                .andReturn();
        JsonNode statusAfterReset = json(mockMvc.perform(get("/sync/42/status").principal(OWNER_PRINCIPAL))
                .andReturn().getResponse().getContentAsString(StandardCharsets.UTF_8)).path("data");
        assertEquals("L2", statusAfterReset.path("syncTier").asText());
        assertFalse(statusAfterReset.path("autoSyncDowngraded").asBoolean());
        assertTrue(statusAfterReset.path("error").isNull() || statusAfterReset.path("error").asText().isBlank());
    }

    @Test
    void ignoresStaleInFlightAutoPullAfterL2Disabled() throws Exception {
        autoTriggerService.updateSetting(USER_ID, PROJECT_ID, "L1");
        latestCursor.set(5L);

        handler.onMessage("dev-1", "sync.pull", objectMapper.readTree(
                "{\"workspace_id\":\"42\",\"from_cursor\":0,\"trigger\":\"auto\"}"));

        // 只回空包（由 batchSender.deliver 执行），不创建自动触发失败或推进游标
        assertEquals(0, autoTriggerService.findSetting(PROJECT_ID).consecutiveFailures());
    }

    private AgentDeviceSyncCursor cursorWith(long cursor) {
        AgentDeviceSyncCursor row = new AgentDeviceSyncCursor();
        row.setDeviceId("dev-1");
        row.setProjectId(PROJECT_ID);
        row.setAppliedCursor(cursor);
        return row;
    }

    private JsonNode json(String raw) throws Exception {
        return objectMapper.readTree(raw);
    }
}
