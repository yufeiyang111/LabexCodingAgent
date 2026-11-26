package com.labex.labexagent.sync;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.mockito.ArgumentMatchers.any;
import static org.mockito.Mockito.mock;
import static org.mockito.Mockito.when;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.post;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.labex.entity.AgentChangeSet;
import com.labex.entity.AgentDevice;
import com.labex.entity.AgentDeviceSyncCursor;
import com.labex.entity.StudentProject;
import com.labex.labexagent.device.AgentDeviceProperties;
import com.labex.labexagent.device.AgentDeviceService;
import com.labex.labexagent.device.DeviceMessageSender;
import com.labex.labexagent.device.DeviceSessionRegistry;
import com.labex.mapper.AgentChangeSetMapper;
import com.labex.mapper.AgentDeviceSyncCursorMapper;
import com.labex.service.StudentProjectService;
import java.util.List;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.test.web.servlet.MvcResult;
import org.springframework.test.web.servlet.setup.MockMvcBuilders;

/**
 * 网页触发链路的契约（FR-T-01、FR-T-03、FR-T-07）。
 *
 * <p>走 MockMvc 而不是直接调 service：其中两条断言只能从 HTTP 层看见——
 * 连点五次得到同一个 {@code inProgress}，以及 {@code status} 的 {@code complete}
 * 判据。直接调 service 会把"前端到底拿到什么"这件事整个绕过。
 *
 * <p>数据库层面的事（真实 SQL、事务、秒级 DATETIME）不在这里验证：
 * 那是 {@code AgentSyncFeedServiceMySqlIsolationTest} 的职责，本类只固定链路语义。
 */
class SyncTriggerControllerTest {

    private static final String WORKSPACE = "42";
    private static final long LATEST_CURSOR = 5L;

    private ObjectMapper objectMapper;
    private MockMvc mockMvc;
    private StudentProjectService projectService;
    private AgentDeviceSyncCursorMapper cursorMapper;
    private AgentChangeSetMapper changeSetMapper;
    private SyncDeviceMessageHandler handler;

    @BeforeEach
    void setUp() {
        objectMapper = new ObjectMapper();
        // recordApplied 用 LambdaUpdateWrapper，需要实体的表信息缓存；standalone 测试里
        // 没有 MyBatis 上下文，按仓库既有做法手工初始化一次。
        if (com.baomidou.mybatisplus.core.metadata.TableInfoHelper.getTableInfo(AgentDeviceSyncCursor.class) == null) {
            com.baomidou.mybatisplus.core.metadata.TableInfoHelper.initTableInfo(
                    new org.apache.ibatis.builder.MapperBuilderAssistant(
                            new com.baomidou.mybatisplus.core.MybatisConfiguration(), ""),
                    AgentDeviceSyncCursor.class);
        }
        projectService = mock(StudentProjectService.class);
        cursorMapper = mock(AgentDeviceSyncCursorMapper.class);
        AgentChangeSetMapper changeSetMapper = mock(AgentChangeSetMapper.class);
        this.changeSetMapper = changeSetMapper;

        StudentProject project = new StudentProject();
        project.setProjectId(42);
        project.setStudentId(1);
        when(projectService.getOwnedProject(any(), any())).thenReturn(project);

        // 云端有 5 个 change-set；设备游标存在时由各用例单独设定。
        when(changeSetMapper.selectObjs(any())).thenReturn(List.of(LATEST_CURSOR));
        when(changeSetMapper.selectCount(any())).thenReturn(LATEST_CURSOR);
        when(cursorMapper.selectOne(any())).thenReturn(null);
        when(cursorMapper.selectList(any())).thenReturn(List.of());
        when(cursorMapper.update(any(), any())).thenReturn(0);
        when(cursorMapper.insert(any(AgentDeviceSyncCursor.class))).thenAnswer(call -> {
            // 让后续 selectOne 能读到刚建的行（模拟真实插入）。
            AgentDeviceSyncCursor inserted = call.getArgument(0);
            when(cursorMapper.selectOne(any())).thenReturn(inserted);
            when(cursorMapper.selectList(any())).thenReturn(List.of(inserted));
            when(cursorMapper.update(any(), any())).thenReturn(1);
            return 1;
        });

        AgentDeviceService deviceService = mock(AgentDeviceService.class);
        AgentDevice device = activeDevice();
        when(deviceService.listByUser(1)).thenReturn(List.of(device));
        when(deviceService.findByDeviceId("dev-1")).thenReturn(device);

        DeviceSessionRegistry registry = new DeviceSessionRegistry(new AgentDeviceProperties());
        DeviceMessageSender sender = new DeviceMessageSender(objectMapper, registry);
        SyncTriggerProperties triggerProperties = new SyncTriggerProperties();
        SyncNotifyService notifier = new SyncNotifyService(sender, triggerProperties);
        SyncSessionRegistry sessions = new SyncSessionRegistry(triggerProperties);
        SyncWorkspaceService workspaceService = new SyncWorkspaceService(
                projectService, deviceService, cursorMapper, changeSetMapper, registry);
        handler = new SyncDeviceMessageHandler(workspaceService,
                mock(SyncDeliveryService.class), mock(SyncBatchSender.class), sessions,
                new SyncTransportProperties());
        mockMvc = MockMvcBuilders
                .standaloneSetup(new SyncTriggerController(workspaceService, notifier, sessions))
                .build();
    }

    /** daemon 发来的 sync.progress 必须原样出现在 status 里（AC-P-02 的网页一半）。 */
    @Test
    void statusCarriesDaemonProgress() throws Exception {
        handler.onMessage("dev-1", "sync.progress", objectMapper.readTree(
                "{\"workspace_id\":\"42\",\"applied\":12,\"total\":73,"
                        + "\"current_path\":\"src/app.js\",\"phase\":\"applying\"}"));

        JsonNode data = status().path("data");
        assertEquals(12, data.path("applied").asInt());
        assertEquals(73, data.path("total").asInt());
        assertEquals("src/app.js", data.path("currentPath").asText());
        assertEquals("applying", data.path("progressPhase").asText());
        assertFalse(data.has("chunks"), "status 不得携带分片内容：4 MB 的批次每次轮询都要下发一遍");
    }

    /** 乱序到达的旧进度帧不得让进度倒退；终态之后的进度一律忽略。 */
    @Test
    void progressNeverMovesBackwardsOrPastTerminalState() throws Exception {
        handler.onMessage("dev-1", "sync.progress", objectMapper.readTree(
                "{\"workspace_id\":\"42\",\"applied\":40,\"total\":73,\"phase\":\"applying\"}"));
        handler.onMessage("dev-1", "sync.progress", objectMapper.readTree(
                "{\"workspace_id\":\"42\",\"applied\":12,\"total\":73,\"phase\":\"applying\"}"));
        assertEquals(40, status().path("data").path("applied").asInt());

        handler.onMessage("dev-1", "sync.applied", objectMapper.readTree(
                "{\"workspace_id\":\"42\",\"applied_cursor\":5,\"conflicts\":[]}"));
        JsonNode data = status().path("data");
        assertEquals("applied", data.path("phase").asText());
        assertEquals(73, data.path("applied").asInt(), "sync.applied 之后进度必须补满，否则显示 97% 却已完成");
    }

    /** 超时扫描生效后 status 必须展示 phase=failed 与非空超时提示，且后续进度帧不得覆盖。 */
    @Test
    void statusShowsTimeoutErrorAndIgnoresLateProgress() throws Exception {
        AgentDeviceService deviceService = mock(AgentDeviceService.class);
        AgentDevice device = activeDevice();
        when(deviceService.listByUser(1)).thenReturn(List.of(device));
        when(deviceService.findByDeviceId("dev-1")).thenReturn(device);
        DeviceSessionRegistry registry = new DeviceSessionRegistry(new AgentDeviceProperties());
        SyncTriggerProperties shortTimeout = new SyncTriggerProperties();
        shortTimeout.setApplyTimeout(java.time.Duration.ofMillis(20));
        SyncSessionRegistry shortSessions = new SyncSessionRegistry(shortTimeout);
        SyncWorkspaceService workspaceService = new SyncWorkspaceService(
                projectService, deviceService, cursorMapper, changeSetMapper, registry);
        SyncDeviceMessageHandler shortHandler = new SyncDeviceMessageHandler(workspaceService,
                mock(SyncDeliveryService.class), mock(SyncBatchSender.class), shortSessions,
                new SyncTransportProperties());
        MockMvc shortMvc = MockMvcBuilders.standaloneSetup(new SyncTriggerController(
                workspaceService, new SyncNotifyService(new DeviceMessageSender(objectMapper, registry), shortTimeout),
                shortSessions)).build();

        SyncSession session = shortSessions.begin("dev-1", 42, LATEST_CURSOR).session();
        session.markDelivering(new SyncDeliveryService.Delivery(
                SyncChannel.WSS_SINGLE_FRAME, new byte[]{1}, List.of(), null, 1L, LATEST_CURSOR,
                1, 42, "hash-1", false, new SyncDeliveryService.Cursor(LATEST_CURSOR, null, "")));
        Thread.sleep(45);
        shortSessions.failTimedOutSessions();

        shortHandler.onMessage("dev-1", "sync.progress", objectMapper.readTree(
                "{\"workspace_id\":\"42\",\"applied\":1,\"total\":1,\"phase\":\"applying\"}"));

        JsonNode data = body(shortMvc.perform(get("/sync/" + WORKSPACE + "/status").principal(() -> "1"))
                .andReturn()).path("data");
        assertEquals("failed", data.path("phase").asText());
        assertFalse(data.path("error").asText().isBlank(), "超时后 status.error 不能为空");
        assertTrue(data.path("error").asText().contains("同步超时"), "error=" + data.path("error").asText());
    }

    private AgentDevice activeDevice() {
        AgentDevice device = new AgentDevice();
        device.setDeviceId("dev-1");
        device.setUserId(1);
        device.setDeviceName("测试机");
        device.setStatus(AgentDeviceService.STATUS_ACTIVE);
        return device;
    }

    /**
     * 读响应体。
     *
     * <p>必须显式指定 UTF-8：standalone MockMvc 下响应头没有 charset，
     * {@code getContentAsString()} 会按 ISO-8859-1 解码，中文错误信息变成乱码——
     * 而断言"错误信息里要有'设备'二字"就会莫名其妙地失败。
     */
    private JsonNode body(MvcResult result) throws Exception {
        return objectMapper.readTree(result.getResponse().getContentAsString(
                java.nio.charset.StandardCharsets.UTF_8));
    }

    private JsonNode trigger() throws Exception {
        return body(mockMvc.perform(post("/sync/" + WORKSPACE + "/pull").principal(() -> "1"))
                .andReturn());
    }

    private JsonNode status() throws Exception {
        return body(mockMvc.perform(get("/sync/" + WORKSPACE + "/status").principal(() -> "1"))
                .andReturn());
    }

    private JsonNode availability() throws Exception {
        return body(mockMvc.perform(get("/sync/" + WORKSPACE + "/device-availability").principal(() -> "1"))
                .andReturn());
    }

    /** 没有已确认设备是正常状态：available=false，而不是错误码（FR-D-01 的判据）。 */
    @Test
    void deviceAvailabilityReportsUnavailableWithoutDevice() throws Exception {
        AgentDeviceService deviceService = mock(AgentDeviceService.class);
        when(deviceService.listByUser(1)).thenReturn(List.of());
        DeviceSessionRegistry registry = new DeviceSessionRegistry(new AgentDeviceProperties());
        SyncWorkspaceService workspaceService = new SyncWorkspaceService(
                projectService, deviceService, cursorMapper, changeSetMapper, registry);
        MockMvc isolated = MockMvcBuilders.standaloneSetup(
                new SyncTriggerController(workspaceService, mock(SyncNotifyService.class),
                        new SyncSessionRegistry(new SyncTriggerProperties()))).build();

        MvcResult result = isolated.perform(
                get("/sync/" + WORKSPACE + "/device-availability").principal(() -> "1")).andReturn();
        JsonNode body = body(result);
        assertEquals(0, body.path("code").asInt(), "没装桌面端不是错误，前端据此走浏览器路径");
        assertFalse(body.path("data").path("available").asBoolean());
        assertFalse(body.path("data").path("online").asBoolean());
    }

    /** 有设备但离线：available=true 且 online=false——两件事必须分开。 */
    @Test
    void deviceAvailabilityDistinguishesAvailableFromOnline() throws Exception {
        JsonNode data = availability().path("data");
        assertTrue(data.path("available").asBoolean());
        // 测试替身里 registry 没有真实连接，所以在线必为 false。
        assertFalse(data.path("online").asBoolean());
        assertEquals("dev-1", data.path("deviceId").asText());
    }

    /** 设备离线时触发必须返回 queued=true（FR-D-03 的三态判据）。 */
    @Test
    void triggerReportsQueuedWhenDeviceOffline() throws Exception {
        JsonNode body = trigger();
        assertEquals(0, body.path("code").asInt());
        assertTrue(body.path("data").path("queued").asBoolean(),
                "设备离线时必须返回 queued=true，否则 UI 会把「排队」显示成「完成」");
        assertFalse(body.path("data").path("inProgress").asBoolean());
    }

    /** 连点五次：只有第一次投递，其余都是 inProgress（AC-T-07）。 */
    @Test
    void repeatedTriggerIsDeduped() throws Exception {
        assertFalse(trigger().path("data").path("inProgress").asBoolean());
        for (int i = 0; i < 4; i++) {
            assertTrue(trigger().path("data").path("inProgress").asBoolean(),
                    "第 " + (i + 2) + " 次点击应被判为进行中");
        }
    }

    /** 从未同步过：phase=idle、appliedCursor=0、complete=false。 */
    @Test
    void statusReportsIdleBeforeAnySync() throws Exception {
        JsonNode data = status().path("data");
        assertEquals("idle", data.path("phase").asText());
        assertEquals(0L, data.path("appliedCursor").asLong());
        assertEquals(LATEST_CURSOR, data.path("latestCursor").asLong());
        assertEquals(LATEST_CURSOR, data.path("pendingChangeSets").asLong());
        assertFalse(data.path("complete").asBoolean(),
                "云端有变更而设备一个都没应用时不能报完成");
    }

    /** 设备游标追平：complete=true、pending=0。 */
    @Test
    void statusReportsCompleteWhenCursorCatchesUp() throws Exception {
        when(cursorMapper.selectOne(any())).thenReturn(cursorOf(LATEST_CURSOR));
        when(changeSetMapper.selectCount(any())).thenReturn(0L);

        JsonNode data = status().path("data");
        assertTrue(data.path("complete").asBoolean());
        assertEquals(LATEST_CURSOR, data.path("appliedCursor").asLong());
        assertEquals(0L, data.path("pendingChangeSets").asLong());
    }

    /** 设备游标超过云端（回退过 change-set）时不能报负的待同步数。 */
    @Test
    void appliedCursorIsClampedToLatest() throws Exception {
        when(cursorMapper.selectOne(any())).thenReturn(cursorOf(LATEST_CURSOR + 10));

        JsonNode data = status().path("data");
        assertEquals(LATEST_CURSOR, data.path("appliedCursor").asLong(),
                "applied 超过 latest 时应夹到 latest，否则前端会显示「已同步 15 / 共 5」");
        assertTrue(data.path("complete").asBoolean());
    }
    /** 未登录必须拒绝。 */
    @Test
    void unauthenticatedTriggerIsRejected() throws Exception {
        JsonNode body = body(mockMvc.perform(post("/sync/" + WORKSPACE + "/pull")).andReturn());
        assertEquals(-1007, body.path("code").asInt());
    }

    /** 不属于自己的 workspace 必须拒绝，且错误码与"未登录"不同。 */
    @Test
    void foreignWorkspaceIsRejected() throws Exception {
        when(projectService.getOwnedProject(any(), any())).thenReturn(null);
        JsonNode body = trigger();
        assertEquals(-1105, body.path("code").asInt());
    }

    /** 没有已确认设备时明确提示，而不是静默不投递。 */
    @Test
    void triggerWithoutActiveDeviceIsRejected() throws Exception {
        AgentDeviceService deviceService = mock(AgentDeviceService.class);
        when(deviceService.listByUser(1)).thenReturn(List.of());
        // 用新的装配覆盖上一条用例留下的 stub。
        AgentChangeSetMapper changeSetMapper = mock(AgentChangeSetMapper.class);
        when(changeSetMapper.selectObjs(any())).thenReturn(List.of(LATEST_CURSOR));
        DeviceSessionRegistry registry = new DeviceSessionRegistry(new AgentDeviceProperties());
        SyncTriggerProperties triggerProperties = new SyncTriggerProperties();
        SyncNotifyService notifier = new SyncNotifyService(
                new DeviceMessageSender(objectMapper, registry), triggerProperties);
        SyncWorkspaceService workspaceService = new SyncWorkspaceService(
                projectService, deviceService, cursorMapper, changeSetMapper, registry);
        MockMvc isolated = MockMvcBuilders.standaloneSetup(new SyncTriggerController(
                workspaceService, notifier, new SyncSessionRegistry(triggerProperties))).build();

        MvcResult result = isolated.perform(post("/sync/" + WORKSPACE + "/pull").principal(() -> "1"))
                .andReturn();
        JsonNode body = body(result);
        assertEquals(-1105, body.path("code").asInt());
        assertTrue(body.path("message").asText().contains("设备"),
                "错误信息应说明缺少设备：" + body.path("message").asText());
    }

    private AgentDeviceSyncCursor cursorOf(long applied) {
        AgentDeviceSyncCursor cursor = new AgentDeviceSyncCursor();
        cursor.setDeviceId("dev-1");
        cursor.setProjectId(42);
        cursor.setAppliedCursor(applied);
        cursor.setConflictCount(0);
        return cursor;
    }

    /**
     * change-set 的读取必须按 (student_id, project_id) 限定。
     *
     * <p>漏掉任何一个条件都仍然"能跑"：查出来的 MAX(change_set_id) 会包含别人的项目，
     * 于是 status 一直显示"还有 N 个待同步"，而设备永远追不平。
     * 这种错误在功能测试里表现为"同步好像永远差一点"，很难归因到一条 SQL。
     */
    @Test
    void latestCursorQueryIsScopedToOwnerAndProject() {
        AgentChangeSetMapper capturing = mock(AgentChangeSetMapper.class);
        when(capturing.selectObjs(any())).thenReturn(List.of(1L));
        AgentDeviceService deviceService = mock(AgentDeviceService.class);
        when(deviceService.listByUser(1)).thenReturn(List.of(activeDevice()));
        DeviceSessionRegistry registry = new DeviceSessionRegistry(new AgentDeviceProperties());
        SyncWorkspaceService service = new SyncWorkspaceService(
                projectService, deviceService, cursorMapper, capturing, registry);

        assertEquals(1L, service.latestCursor(1, 42));
        // QueryWrapper.toString() 只有对象 id；条件要取 SQL 片段才看得见。
        org.mockito.ArgumentCaptor<com.baomidou.mybatisplus.core.conditions.Wrapper<AgentChangeSet>> captor =
                org.mockito.ArgumentCaptor.forClass(com.baomidou.mybatisplus.core.conditions.Wrapper.class);
        org.mockito.Mockito.verify(capturing).selectObjs(captor.capture());
        String sql = ((com.baomidou.mybatisplus.core.conditions.AbstractWrapper<?, ?, ?>) captor.getValue())
                .getSqlSegment();
        assertTrue(sql.contains("student_id"), "查询必须带 student_id：" + sql);
        assertTrue(sql.contains("project_id"), "查询必须带 project_id：" + sql);

        when(capturing.selectObjs(any())).thenReturn(List.of());
        assertEquals(0L, service.latestCursor(1, 42), "没有 change-set 时应返回 0 而不是 null");
    }
}
