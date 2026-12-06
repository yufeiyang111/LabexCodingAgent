package com.labex.labexagent.sync;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.mockito.ArgumentMatchers.any;
import static org.mockito.Mockito.mock;
import static org.mockito.Mockito.when;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.put;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.labex.entity.AgentDevice;
import com.labex.entity.StudentProject;
import com.labex.labexagent.device.AgentDeviceService;
import com.labex.labexagent.device.DevicePendingNotifier;
import com.labex.labexagent.device.DeviceSessionRegistry;
import com.labex.mapper.AgentChangeSetMapper;
import com.labex.mapper.AgentDeviceSyncCursorMapper;
import com.labex.mapper.AgentProjectSyncSettingMapper;
import com.labex.service.StudentProjectService;
import java.util.List;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.springframework.http.MediaType;
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.test.web.servlet.MvcResult;
import org.springframework.test.web.servlet.setup.MockMvcBuilders;

/** FR-T-09 显式目标设备的 REST 契约：PUT /sync/{workspaceId}/target-device。 */
class SyncTargetDeviceControllerTest {

    private static final String WORKSPACE = "42";

    private ObjectMapper objectMapper;
    private MockMvc mockMvc;

    @BeforeEach
    void setUp() {
        objectMapper = new ObjectMapper();

        StudentProjectService projectService = mock(StudentProjectService.class);
        StudentProject project = new StudentProject();
        project.setProjectId(42);
        project.setStudentId(1);
        when(projectService.getOwnedProject(any(), any())).thenReturn(project);

        AgentDeviceService deviceService = mock(AgentDeviceService.class);
        AgentDevice device = new AgentDevice();
        device.setDeviceId("dev-a");
        device.setUserId(1);
        device.setStatus(AgentDeviceService.STATUS_ACTIVE);
        when(deviceService.listByUser(1)).thenReturn(List.of(device));

        AgentProjectSyncSettingMapper settingMapper = SyncSettingMapperStub.create(42);
        SyncWorkspaceService workspaceService = new SyncWorkspaceService(
                projectService, deviceService,
                mock(AgentDeviceSyncCursorMapper.class),
                mock(AgentChangeSetMapper.class),
                mock(DeviceSessionRegistry.class),
                settingMapper);
        SyncAutoTriggerService autoTrigger = new SyncAutoTriggerService(
                settingMapper, workspaceService, mock(DevicePendingNotifier.class),
                null, new SyncTriggerProperties(), deviceService);

        mockMvc = MockMvcBuilders.standaloneSetup(new SyncTriggerController(
                workspaceService, mock(SyncNotifyService.class),
                new SyncSessionRegistry(new SyncTriggerProperties()), autoTrigger)).build();
    }

    /** 设置成功返回目标设备；GET settings 能读回同一个值（前端下拉框的数据来源）。 */
    @Test
    void settingTargetIsVisibleInSettings() throws Exception {
        JsonNode put = body(mockMvc.perform(put("/sync/" + WORKSPACE + "/target-device")
                .principal(() -> "1")
                .contentType(MediaType.APPLICATION_JSON)
                .content("{\"deviceId\":\"dev-a\"}")).andReturn());
        assertEquals(0, put.path("code").asInt(), put.toString());
        assertEquals("dev-a", put.path("data").path("targetDeviceId").asText());

        JsonNode settings = body(mockMvc.perform(get("/sync/" + WORKSPACE + "/settings")
                .principal(() -> "1")).andReturn());
        assertEquals("dev-a", settings.path("data").path("targetDeviceId").asText());
    }

    /** deviceId 为空表示清除选择，允许回到自动解析。 */
    @Test
    void clearingTargetReturnsNull() throws Exception {
        mockMvc.perform(put("/sync/" + WORKSPACE + "/target-device").principal(() -> "1")
                .contentType(MediaType.APPLICATION_JSON).content("{\"deviceId\":\"dev-a\"}"));
        JsonNode cleared = body(mockMvc.perform(put("/sync/" + WORKSPACE + "/target-device")
                .principal(() -> "1")
                .contentType(MediaType.APPLICATION_JSON)
                .content("{\"deviceId\":null}")).andReturn());
        assertEquals(0, cleared.path("code").asInt());
        assertNull(cleared.path("data").path("targetDeviceId").textValue());
    }

    /** 未确认设备 → 业务错误码，不是 500。 */
    @Test
    void unknownDeviceReturnsBusinessError() throws Exception {
        JsonNode result = body(mockMvc.perform(put("/sync/" + WORKSPACE + "/target-device")
                .principal(() -> "1")
                .contentType(MediaType.APPLICATION_JSON)
                .content("{\"deviceId\":\"dev-ghost\"}")).andReturn());
        assertEquals(-1105, result.path("code").asInt());
    }

    private JsonNode body(MvcResult result) throws Exception {
        return objectMapper.readTree(result.getResponse().getContentAsString());
    }
}
