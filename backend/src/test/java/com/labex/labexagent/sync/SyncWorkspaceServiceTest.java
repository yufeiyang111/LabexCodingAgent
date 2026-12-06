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
import com.labex.entity.AgentProjectSyncSetting;
import com.labex.labexagent.device.AgentDeviceService;
import com.labex.labexagent.device.DeviceSessionRegistry;
import com.labex.mapper.AgentChangeSetMapper;
import com.labex.mapper.AgentDeviceMapper;
import com.labex.mapper.AgentDeviceSyncCursorMapper;
import com.labex.mapper.AgentProjectSyncSettingMapper;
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
    private AgentProjectSyncSettingMapper settingMapper;
    private SyncWorkspaceService workspaceService;

    @BeforeEach
    void setUp() {
        deviceService = mock(AgentDeviceService.class);
        cursorMapper = mock(AgentDeviceSyncCursorMapper.class);
        sessionRegistry = mock(DeviceSessionRegistry.class);
        settingMapper = mock(AgentProjectSyncSettingMapper.class);
        workspaceService = new SyncWorkspaceService(
                mock(StudentProjectService.class),
                deviceService,
                cursorMapper,
                mock(AgentChangeSetMapper.class),
                sessionRegistry,
                settingMapper);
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

    /** (d) 用户显式指定了设备 → 必须投给该设备，即使另一台在线且有更新的游标。 */
    @Test
    void explicitTargetOverridesStickyCursorDevice() {
        AgentDevice selected = activeDevice("dev-selected");
        AgentDevice sticky = activeDevice("dev-sticky");
        when(deviceService.listByUser(1)).thenReturn(List.of(sticky, selected));
        when(sessionRegistry.isOnline(any())).thenReturn(true);
        when(cursorMapper.selectList(any())).thenReturn(List.of(cursorRow("dev-sticky", 42, 9L)));
        when(settingMapper.selectById(42)).thenReturn(settingRow("dev-selected"));

        AgentDevice chosen = workspaceService.resolveTargetDevice(1, 42);
        assertEquals("dev-selected", chosen.getDeviceId());
    }

    /** (e) 显式指定的设备离线 → 按 FR-T-09 排队给它，绝不静默改投另一台在线设备。 */
    @Test
    void explicitTargetOfflineQueuesToItInsteadOfSwitchingDevices() {
        AgentDevice selected = activeDevice("dev-selected");
        AgentDevice other = activeDevice("dev-other");
        when(deviceService.listByUser(1)).thenReturn(List.of(other, selected));
        when(sessionRegistry.isOnline("dev-selected")).thenReturn(false);
        when(sessionRegistry.isOnline("dev-other")).thenReturn(true);
        when(cursorMapper.selectList(any())).thenReturn(List.of(cursorRow("dev-other", 42, 9L)));
        when(settingMapper.selectById(42)).thenReturn(settingRow("dev-selected"));

        AgentDevice chosen = workspaceService.resolveTargetDevice(1, 42);
        assertEquals("dev-selected", chosen.getDeviceId(),
                "显式选择优先：设备离线时排队，不得改投其它设备");
    }

    /** (f) 显式指定的设备已不在 active 列表（吊销/未确认）→ 忽略陈旧选择，回落自动解析。 */
    @Test
    void staleExplicitTargetFallsBackToAutomaticResolution() {
        AgentDevice online = activeDevice("dev-online");
        when(deviceService.listByUser(1)).thenReturn(List.of(online));
        when(sessionRegistry.isOnline("dev-online")).thenReturn(true);
        when(cursorMapper.selectList(any())).thenReturn(List.of());
        when(settingMapper.selectById(42)).thenReturn(settingRow("dev-revoked"));

        AgentDevice chosen = workspaceService.resolveTargetDevice(1, 42);
        assertEquals("dev-online", chosen.getDeviceId());
    }

    /** (g) 未做显式选择（列为空）→ 行为与之前完全一致。 */
    @Test
    void absentExplicitTargetKeepsExistingPriority() {
        AgentDevice newer = activeDevice("dev-new");
        AgentDevice older = activeDevice("dev-old");
        when(deviceService.listByUser(1)).thenReturn(List.of(newer, older));
        when(sessionRegistry.isOnline(any())).thenReturn(true);
        when(cursorMapper.selectList(any())).thenReturn(List.of(cursorRow("dev-old", 42, 5L)));
        when(settingMapper.selectById(42)).thenReturn(null);

        AgentDevice chosen = workspaceService.resolveTargetDevice(1, 42);
        assertEquals("dev-old", chosen.getDeviceId());
    }

    private static AgentProjectSyncSetting settingRow(String targetDeviceId) {
        AgentProjectSyncSetting row = new AgentProjectSyncSetting();
        row.setProjectId(42);
        row.setUserId(1);
        row.setSyncTier("L1");
        row.setTargetDeviceId(targetDeviceId);
        return row;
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
