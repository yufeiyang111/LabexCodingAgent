package com.labex.labexagent.sync;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.mockito.ArgumentMatchers.any;
import static org.mockito.Mockito.mock;
import static org.mockito.Mockito.verify;
import static org.mockito.Mockito.when;

import com.baomidou.mybatisplus.core.conditions.Wrapper;
import com.labex.entity.AgentDevice;
import com.labex.entity.AgentDeviceSyncCursor;
import com.labex.labexagent.device.AgentDeviceService;
import com.labex.labexagent.device.DeviceSessionRegistry;
import com.labex.mapper.AgentChangeSetMapper;
import com.labex.mapper.AgentDeviceMapper;
import com.labex.mapper.AgentDeviceSyncCursorMapper;
import com.labex.service.StudentProjectService;
import java.time.LocalDateTime;
import java.util.List;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.mockito.ArgumentCaptor;

/** 多设备目标解析优先级与同秒绑定排序兜底（FR-T-09）。 */
class SyncWorkspaceServiceTest {

    private AgentDeviceService deviceService;
    private AgentDeviceSyncCursorMapper cursorMapper;
    private DeviceSessionRegistry sessionRegistry;
    private SyncWorkspaceService workspaceService;

    @BeforeEach
    void setUp() {
        deviceService = mock(AgentDeviceService.class);
        cursorMapper = mock(AgentDeviceSyncCursorMapper.class);
        sessionRegistry = mock(DeviceSessionRegistry.class);
        workspaceService = new SyncWorkspaceService(
                mock(StudentProjectService.class),
                deviceService,
                cursorMapper,
                mock(AgentChangeSetMapper.class),
                sessionRegistry);
    }

    /** (a) 两台都在线、其中一台有该项目游标行 → 必须粘住有游标那台，即使另一台绑定更新。 */
    @Test
    void prefersOnlineDeviceWithCursorOverNewerOnlineDevice() {
        AgentDevice newer = activeDevice("dev-new");
        AgentDevice older = activeDevice("dev-old");
        when(deviceService.listByUser(1)).thenReturn(List.of(newer, older));
        when(sessionRegistry.isOnline("dev-new")).thenReturn(true);
        when(sessionRegistry.isOnline("dev-old")).thenReturn(true);
        when(cursorMapper.selectList(any())).thenReturn(List.of(cursorRow("dev-old", 42, 5L)));

        AgentDevice chosen = workspaceService.resolveTargetDevice(1, 42);
        assertEquals("dev-old", chosen.getDeviceId());
    }

    /** (b) 两台都在线且均无游标行 → 选最近绑定的那台。 */
    @Test
    void picksNewestBoundWhenMultipleOnlineDevicesHaveNoCursor() {
        AgentDevice newer = activeDevice("dev-new");
        AgentDevice older = activeDevice("dev-old");
        when(deviceService.listByUser(1)).thenReturn(List.of(newer, older));
        when(sessionRegistry.isOnline("dev-new")).thenReturn(true);
        when(sessionRegistry.isOnline("dev-old")).thenReturn(true);
        when(cursorMapper.selectList(any())).thenReturn(List.of());

        AgentDevice chosen = workspaceService.resolveTargetDevice(1, 42);
        assertEquals("dev-new", chosen.getDeviceId());
    }

    /** (c) 有游标那台掉线、另一台在线 → 必须投给在线那台，绝不投进掉线设备的离线队列。 */
    @Test
    void neverRoutesToOfflineCursorDeviceWhenAnotherDeviceIsOnline() {
        AgentDevice newer = activeDevice("dev-new");
        AgentDevice olderWithCursor = activeDevice("dev-old");
        when(deviceService.listByUser(1)).thenReturn(List.of(newer, olderWithCursor));
        when(sessionRegistry.isOnline("dev-old")).thenReturn(false);
        when(sessionRegistry.isOnline("dev-new")).thenReturn(true);
        when(cursorMapper.selectList(any())).thenReturn(List.of(cursorRow("dev-old", 42, 5L)));

        AgentDevice chosen = workspaceService.resolveTargetDevice(1, 42);
        assertEquals("dev-new", chosen.getDeviceId());
    }

    /** 零在线兜底 → 选最近绑定的 active 设备。 */
    @Test
    void fallsBackToNewestActiveDeviceWhenAllOffline() {
        AgentDevice newer = activeDevice("dev-new");
        AgentDevice older = activeDevice("dev-old");
        when(deviceService.listByUser(1)).thenReturn(List.of(newer, older));
        when(sessionRegistry.isOnline(any())).thenReturn(false);
        when(cursorMapper.selectList(any())).thenReturn(List.of(cursorRow("dev-old", 42, 5L)));

        AgentDevice chosen = workspaceService.resolveTargetDevice(1, 42);
        assertEquals("dev-new", chosen.getDeviceId());
    }

    /** 同秒注册两台设备时 DATETIME 相等，listByUser 必须按 id DESC 兜底保证最近绑定在前。 */
    @Test
    @SuppressWarnings("unchecked")
    void listByUserUsesIdDescAsTieBreakerForSameSecondBoundAt() {
        if (com.baomidou.mybatisplus.core.metadata.TableInfoHelper.getTableInfo(AgentDevice.class) == null) {
            com.baomidou.mybatisplus.core.metadata.TableInfoHelper.initTableInfo(
                    new org.apache.ibatis.builder.MapperBuilderAssistant(
                            new com.baomidou.mybatisplus.core.MybatisConfiguration(), ""),
                    AgentDevice.class);
        }
        AgentDeviceMapper mapper = mock(AgentDeviceMapper.class);
        when(mapper.selectList(any())).thenReturn(List.of());
        AgentDeviceService service = new AgentDeviceService(mapper);

        service.listByUser(1);

        ArgumentCaptor<Wrapper<AgentDevice>> captor = ArgumentCaptor.forClass(Wrapper.class);
        verify(mapper).selectList(captor.capture());
        String sql = captor.getValue().getSqlSegment();
        assertTrue(sql.contains("bound_at DESC"), "必须按绑定时间倒序：" + sql);
        assertTrue(sql.contains("id DESC"), "同秒绑定必须有 id DESC 兜底：" + sql);
    }

    private static AgentDevice activeDevice(String deviceId) {
        AgentDevice device = new AgentDevice();
        device.setDeviceId(deviceId);
        device.setUserId(1);
        device.setStatus(AgentDeviceService.STATUS_ACTIVE);
        return device;
    }

    private static AgentDeviceSyncCursor cursorRow(String deviceId, int projectId, long applied) {
        AgentDeviceSyncCursor row = new AgentDeviceSyncCursor();
        row.setDeviceId(deviceId);
        row.setProjectId(projectId);
        row.setAppliedCursor(applied);
        row.setLastApplyAt(LocalDateTime.now().minusMinutes(1));
        return row;
    }
}
