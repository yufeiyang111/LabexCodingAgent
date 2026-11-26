package com.labex.labexagent.sync;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.mockito.ArgumentMatchers.any;
import static org.mockito.Mockito.mock;
import static org.mockito.Mockito.when;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.labex.entity.AgentDevice;
import com.labex.entity.AgentDeviceSyncCursor;
import com.labex.entity.StudentProject;
import com.labex.labexagent.device.AgentDeviceProperties;
import com.labex.labexagent.device.AgentDeviceService;
import com.labex.labexagent.device.DeviceSessionRegistry;
import com.labex.mapper.AgentChangeSetMapper;
import com.labex.mapper.AgentDeviceSyncCursorMapper;
import com.labex.service.StudentProjectService;
import java.util.List;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;

/** 设备同步上行消息处理：sync.batch.complete 相位推进与哈希校验。 */
class SyncDeviceMessageHandlerTest {

    private ObjectMapper objectMapper;
    private SyncSessionRegistry sessions;
    private SyncDeviceMessageHandler handler;

    @BeforeEach
    void setUp() {
        objectMapper = new ObjectMapper();
        if (com.baomidou.mybatisplus.core.metadata.TableInfoHelper.getTableInfo(AgentDeviceSyncCursor.class) == null) {
            com.baomidou.mybatisplus.core.metadata.TableInfoHelper.initTableInfo(
                    new org.apache.ibatis.builder.MapperBuilderAssistant(
                            new com.baomidou.mybatisplus.core.MybatisConfiguration(), ""),
                    AgentDeviceSyncCursor.class);
        }
        StudentProjectService projectService = mock(StudentProjectService.class);
        StudentProject project = new StudentProject();
        project.setProjectId(42);
        project.setStudentId(1);
        when(projectService.getOwnedProject(1, 42)).thenReturn(project);

        AgentDeviceService deviceService = mock(AgentDeviceService.class);
        AgentDevice device = new AgentDevice();
        device.setDeviceId("dev-1");
        device.setUserId(1);
        device.setStatus(AgentDeviceService.STATUS_ACTIVE);
        when(deviceService.findByDeviceId("dev-1")).thenReturn(device);
        when(deviceService.listByUser(1)).thenReturn(List.of(device));

        AgentDeviceSyncCursorMapper cursorMapper = mock(AgentDeviceSyncCursorMapper.class);
        AgentChangeSetMapper changeSetMapper = mock(AgentChangeSetMapper.class);
        when(changeSetMapper.selectObjs(any())).thenReturn(List.of(5L));

        SyncWorkspaceService workspaceService = new SyncWorkspaceService(
                projectService, deviceService, cursorMapper, changeSetMapper,
                new DeviceSessionRegistry(new AgentDeviceProperties()));
        sessions = new SyncSessionRegistry(new SyncTriggerProperties());
        handler = new SyncDeviceMessageHandler(workspaceService,
                mock(SyncDeliveryService.class), mock(SyncBatchSender.class),
                sessions, new SyncTransportProperties());
    }

    @Test
    void supportsSyncBatchComplete() {
        assertTrue(handler.supports("sync.batch.complete"));
    }

    @Test
    void batchCompleteAdvancesToBatchCompleteThenApplied() throws Exception {
        SyncSession session = sessions.begin("dev-1", 42, 5L).session();
        session.markDelivering(new SyncDeliveryService.Delivery(
                SyncChannel.WSS_CHUNKED, null,
                List.of(new SyncChunk("42", "cs5-300", 0, 1, "", "00000000")),
                null, 300L, 5L, 2, 42, "abc123", false,
                new SyncDeliveryService.Cursor(5L, null, "")));

        handler.onMessage("dev-1", "sync.batch.complete", objectMapper.readTree(
                "{\"workspace_id\":\"42\",\"batch_id\":\"cs5-300\",\"package_hash\":\"abc123\"}"));

        assertEquals(SyncSessionRegistry.Phase.BATCH_COMPLETE, session.phase());
        assertTrue(session.chunks().isEmpty());

        handler.onMessage("dev-1", "sync.applied", objectMapper.readTree(
                "{\"workspace_id\":\"42\",\"applied_cursor\":5,\"conflicts\":[]}"));
        assertEquals(SyncSessionRegistry.Phase.APPLIED, session.phase());
    }

    @Test
    void batchCompleteRejectsMismatchedPackageHashAndFailsSession() throws Exception {
        SyncSession session = sessions.begin("dev-1", 42, 5L).session();
        session.markDelivering(new SyncDeliveryService.Delivery(
                SyncChannel.WSS_CHUNKED, null,
                List.of(new SyncChunk("42", "cs5-300", 0, 1, "", "00000000")),
                null, 300L, 5L, 2, 42, "expected-hash", false,
                new SyncDeliveryService.Cursor(5L, null, "")));

        assertThrows(IllegalArgumentException.class, () ->
                handler.onMessage("dev-1", "sync.batch.complete", objectMapper.readTree(
                        "{\"workspace_id\":\"42\",\"batch_id\":\"cs5-300\",\"package_hash\":\"wrong-hash\"}")));

        assertEquals(SyncSessionRegistry.Phase.FAILED, session.phase());
        assertTrue(session.error().contains("哈希"));
    }

    @Test
    void batchCompleteRequiresWorkspaceBatchAndHash() throws Exception {
        for (String json : List.of(
                "{\"batch_id\":\"b1\",\"package_hash\":\"h\"}",
                "{\"workspace_id\":\"42\",\"package_hash\":\"h\"}",
                "{\"workspace_id\":\"42\",\"batch_id\":\"b1\"}")) {
            assertThrows(IllegalArgumentException.class, () ->
                    handler.onMessage("dev-1", "sync.batch.complete", objectMapper.readTree(json)));
        }
    }
}
